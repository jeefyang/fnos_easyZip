package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/codepage"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
	"easyzip/internal/fingerprint"
	"easyzip/internal/identity"
	"easyzip/internal/paths"
)

// maxEntriesLimit 是单页条目数上限；UI 首屏只要一百多条。
const (
	defaultEntriesLimit = 200
	maxEntriesLimit     = 1000

	defaultPreviewBytes = 256 << 10
	maxPreviewBytes     = 1 << 20
	// 预览会先把整条解到临时目录，超过此大小的条目不预览，避免撑爆 /tmp。
	maxPreviewEntryBytes = 64 << 20
)

// ArchiveEngine 是条目列表与内容预览需要的最小引擎接口，*engine.Manager 直接满足。
type ArchiveEngine interface {
	List(ctx context.Context, req engine.ListRequest) (engine.ListResult, error)
	Extract(ctx context.Context, req engine.ExtractRequest, onProgress func(engine.Progress)) error
}

type archiveEntryData struct {
	Index       int    `json:"index"`
	NameRaw     []byte `json:"nameRaw"`
	NameDisplay string `json:"nameDisplay"`
	IsDir       bool   `json:"isDir"`
	Size        int64  `json:"size"`
	PackedSize  int64  `json:"packedSize,omitempty"`
	Modified    string `json:"modified,omitempty"`
	Encrypted   bool   `json:"encrypted,omitempty"`
}

type archiveEntriesData struct {
	Entries          []archiveEntryData `json:"entries"`
	Offset           int                `json:"offset"`
	Limit            int                `json:"limit"`
	Total            int                `json:"total"`
	EncodingDetected string             `json:"encodingDetected"`
	Confidence       float64            `json:"confidence"`
	NeedsFix         bool               `json:"needsFix"`
	EncodingManual   bool               `json:"encodingManual"`
	Fingerprint      string             `json:"fingerprint,omitempty"`
}

type archiveAccess struct {
	id          identity.Identity
	group       extract.Group
	fingerprint string
}

// resolveArchiveAccess 串起「路径授权 → 卷组归并 → 成员可读」，失败时已写响应。
// 条目列表与内容预览共用；任何一步失败都拒绝，不 fail-open。
func (s *Server) resolveArchiveAccess(w http.ResponseWriter, r *http.Request) (archiveAccess, bool) {
	var out archiveAccess
	if s.Engine == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "引擎未配置", "反馈诊断信息")
		return out, false
	}
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return out, false
	}
	rawPath := r.URL.Query().Get("path")
	if strings.TrimSpace(rawPath) == "" {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "缺少压缩包路径", "选择一个压缩包")
		return out, false
	}
	real, err := s.authorize(r.Context(), authz.OpRead, rawPath)
	if err != nil {
		FailApp(w, err)
		return out, false
	}
	group, err := extract.ResolveGroup(real[0])
	if err != nil {
		FailApp(w, err)
		return out, false
	}
	// 列表与预览可能跨卷读取，与解压一致：成员全部可读才放行。
	if s.Access == nil {
		Fail(w, http.StatusForbidden, string(apperr.CodeACLDenied), "没有权限执行此操作", "请重新授权目录")
		return out, false
	}
	if _, err := s.Access.Check(r.Context(), id.UID, authz.OpRead, group.Members...); err != nil {
		FailApp(w, err)
		return out, false
	}
	out.id = id
	out.group = group
	out.fingerprint = s.fingerprintOf(group.First)
	return out, true
}

// handleArchiveEntries 实现 SPEC §9.2 的条目列表。编码相关字段与预览共用：
// nameRaw/nameDisplay 逐条返回，encodingDetected/confidence/needsFix/
// encodingManual 是整包判定结果。
func (s *Server) handleArchiveEntries(w http.ResponseWriter, r *http.Request) {
	access, ok := s.resolveArchiveAccess(w, r)
	if !ok {
		return
	}
	id := access.id
	group := access.group
	fp := access.fingerprint
	q := r.URL.Query()

	manual, ok := s.resolveManualEncoding(w, r, id.UID, fp)
	if !ok {
		return
	}

	res, err := s.Engine.List(r.Context(), engine.ListRequest{
		Archive:  group.First,
		Password: q.Get("password"),
	})
	if err != nil {
		FailApp(w, err)
		return
	}
	s.touchVaultPassword(id.UID, q.Get("password"))

	offset, limit, bad := parsePage(q.Get("offset"), q.Get("limit"))
	if bad {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "分页参数不合法", "offset ≥ 0，limit 1–1000")
		return
	}
	enc := ""
	detected := res.Encoding
	confidence := res.Confidence
	needsFix := res.NeedsFix
	manualSet := manual != ""
	if manualSet {
		detected = manual
		confidence = 1
		if manual != "utf-8" {
			enc = manual
		}
		needsFix = false
		for _, e := range res.Entries {
			if !utf8.Valid(e.NameRaw) {
				needsFix = true
				break
			}
		}
	} else {
		enc = codepage.DisplayEncoding(res.Encoding, res.Confidence)
	}

	total := len(res.Entries)
	end := offset + limit
	if offset > total {
		offset = total
	}
	if end > total {
		end = total
	}
	entries := make([]archiveEntryData, 0, end-offset)
	for i := offset; i < end; i++ {
		e := res.Entries[i]
		entries = append(entries, archiveEntryData{
			Index:       i,
			NameRaw:     e.NameRaw,
			NameDisplay: codepage.DisplayName(e.NameRaw, enc),
			IsDir:       e.IsDir,
			Size:        e.Size,
			PackedSize:  e.PackedSize,
			Modified:    e.Modified,
			Encrypted:   e.Encrypted,
		})
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: archiveEntriesData{
		Entries:          entries,
		Offset:           offset,
		Limit:            limit,
		Total:            total,
		EncodingDetected: detected,
		Confidence:       confidence,
		NeedsFix:         needsFix,
		EncodingManual:   manualSet,
		Fingerprint:      fp,
	}})
}

// resolveManualEncoding 合并查询参数与按内容指纹记住的手动编码。
func (s *Server) resolveManualEncoding(w http.ResponseWriter, r *http.Request, uid int, fp string) (string, bool) {
	manual, bad := parseEncoding(r.URL.Query().Get("encoding"))
	if bad {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件名编码取值不合法", "选择自动或受支持的编码")
		return "", false
	}
	if manual != "" || s.Store == nil || fp == "" {
		return manual, true
	}
	enc, found, err := s.Store.Encoding(strconv.Itoa(uid), fp)
	if err != nil || !found {
		return manual, true
	}
	if canon, ok := codepage.Canonical(enc); ok && canon != "auto" {
		return canon, true
	}
	return manual, true
}

type archivePreviewData struct {
	EntryID        int     `json:"entryId"`
	Name           string  `json:"name"`
	NameRaw        []byte  `json:"nameRaw"`
	NameDisplay    string  `json:"nameDisplay"`
	EncodingDet    string  `json:"encodingDetected"`
	Confidence     float64 `json:"confidence"`
	NeedsFix       bool    `json:"needsFix"`
	EncodingManual bool    `json:"encodingManual"`
	Kind           string  `json:"kind"` // text | image | binary
	MIME           string  `json:"mime"`
	Encoding       string  `json:"encoding,omitempty"`
	Content        string  `json:"content,omitempty"`
	Base64         bool    `json:"base64,omitempty"`
	Size           int64   `json:"size"`
	Truncated      bool    `json:"truncated"`
}

// handleArchivePreview 实现 SPEC §9.2 的单条目内容预览：按条目序号取一条，
// 解到系统临时目录后最多读 maxBytes 字节。图片与二进制以 base64 返回，
// 文本直接解码；超限由 truncated 标记。
func (s *Server) handleArchivePreview(w http.ResponseWriter, r *http.Request) {
	access, ok := s.resolveArchiveAccess(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	entryID, err := strconv.Atoi(strings.TrimSpace(q.Get("entryId")))
	if err != nil || entryID < 0 {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "条目序号不合法", "使用条目列表返回的 index")
		return
	}
	maxBytes, ok := parsePreviewBytes(q.Get("maxBytes"))
	if !ok {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "预览字节数不合法", "maxBytes 为正整数")
		return
	}
	manual, ok := s.resolveManualEncoding(w, r, access.id.UID, access.fingerprint)
	if !ok {
		return
	}
	password := q.Get("password")
	res, err := s.Engine.List(r.Context(), engine.ListRequest{
		Archive:  access.group.First,
		Password: password,
	})
	if err != nil {
		FailApp(w, err)
		return
	}
	if entryID >= len(res.Entries) {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "条目不存在", "刷新包内文件列表后重试")
		return
	}
	entry := res.Entries[entryID]
	if entry.IsDir {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件夹不能预览", "选择一个文件")
		return
	}
	if entry.Size > maxPreviewEntryBytes {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件过大，暂不支持预览", "下载或解压后查看")
		return
	}
	enc := codepage.DisplayEncoding(res.Encoding, res.Confidence)
	detected, confidence, needsFix := res.Encoding, res.Confidence, res.NeedsFix
	manualSet := manual != ""
	if manualSet {
		detected, confidence = manual, 1
		enc = manual
		if manual == "utf-8" {
			enc = ""
		}
		needsFix = !utf8.Valid(entry.NameRaw)
	}
	display := codepage.DisplayName(entry.NameRaw, enc)
	data := archivePreviewData{
		EntryID:        entryID,
		Name:           display,
		NameRaw:        entry.NameRaw,
		NameDisplay:    display,
		EncodingDet:    detected,
		Confidence:     confidence,
		NeedsFix:       needsFix,
		EncodingManual: manualSet,
		Size:           entry.Size,
	}

	tmp, err := os.MkdirTemp("", "easyzip-preview-")
	if err != nil {
		FailApp(w, apperr.Wrap(err, "创建预览临时目录失败"))
		return
	}
	defer os.RemoveAll(tmp)
	// 引擎按归档内原始字节过滤条目；显示名只用于界面。
	if err := s.Engine.Extract(r.Context(), engine.ExtractRequest{
		Archive:   access.group.First,
		Dest:      tmp,
		Password:  password,
		Entries:   []string{string(entry.NameRaw)},
		Encrypted: entry.Encrypted,
	}, nil); err != nil {
		FailApp(w, err)
		return
	}
	path, err := extractedFile(tmp, string(entry.NameRaw))
	if err != nil {
		Fail(w, http.StatusInternalServerError, string(apperr.CodeInternal), "预览文件未生成", "换一个条目或反馈诊断信息")
		return
	}
	s.touchVaultPassword(access.id.UID, password)
	buf, truncated, err := readPreview(path, maxBytes)
	if err != nil {
		FailApp(w, err)
		return
	}
	if fi, statErr := os.Stat(path); statErr == nil {
		data.Size = fi.Size()
	}
	data.Truncated = truncated
	data.MIME, data.Kind = previewMIME(display)
	if data.Kind == "text" {
		if truncated {
			buf = trimIncompleteUTF8(buf)
		}
		if utf8.Valid(buf) {
			data.Content = string(buf)
		} else {
			enc := manual
			if enc == "" {
				enc = "gb18030"
			}
			if decoded, decErr := codepage.Decode(string(buf), enc); decErr == nil {
				data.Content = decoded
				data.Encoding = enc
			} else {
				data.Content = strings.ToValidUTF8(string(buf), "�")
			}
		}
	} else if data.Kind == "image" || data.Kind == "binary" {
		data.Content = base64.StdEncoding.EncodeToString(buf)
		data.Base64 = true
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: data})
}

// touchVaultPassword 在带密码读取成功时更新密码库的最近使用时间。
func (s *Server) touchVaultPassword(uid int, password string) {
	if s.Vault == nil || password == "" {
		return
	}
	if err := s.Vault.TouchPassword(strconv.Itoa(uid), password, time.Now().UTC()); err != nil {
		slog.Warn("记录密码使用失败", "uid", uid, "err", err)
	}
}

func parsePreviewBytes(raw string) (int, bool) {
	if strings.TrimSpace(raw) == "" {
		return defaultPreviewBytes, true
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0, false
	}
	if v > maxPreviewBytes {
		v = maxPreviewBytes
	}
	return v, true
}

// extractedFile 优先按条目原始名定位落盘文件；名字被引擎清洗时，
// 只有临时目录里恰好一个普通文件才接受，避免把别的残留物当预览。
func extractedFile(root, rawName string) (string, error) {
	if safe, ok := paths.SanitizeEntry(rawName); ok {
		candidate := filepath.Join(root, filepath.FromSlash(safe))
		if fi, err := os.Lstat(candidate); err == nil && fi.Mode().IsRegular() {
			return candidate, nil
		}
	}
	var found string
	count := 0
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Type().IsRegular() {
			found = path
			count++
		}
		return nil
	})
	if walkErr != nil {
		return "", walkErr
	}
	if count != 1 {
		return "", os.ErrNotExist
	}
	return found, nil
}

func readPreview(path string, maxBytes int) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, apperr.NotFound()
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, false, apperr.Wrap(err, "读取预览文件失败")
	}
	if len(buf) > maxBytes {
		return buf[:maxBytes], true, nil
	}
	return buf, false, nil
}

// previewMIME 按扩展名给出预览类型；未知类型按二进制处理。
// trimIncompleteUTF8 在截断处可能切到半个多字节字符时，退回完整的 UTF-8 前缀。
func trimIncompleteUTF8(buf []byte) []byte {
	if utf8.Valid(buf) {
		return buf
	}
	for i := 1; i <= utf8.UTFMax && i < len(buf); i++ {
		if utf8.Valid(buf[:len(buf)-i]) {
			return buf[:len(buf)-i]
		}
	}
	return buf
}

// previewMIME 按扩展名给出预览类型；未知类型按二进制处理。
func previewMIME(name string) (string, string) {
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	base := mimeType
	if i := strings.IndexByte(base, ';'); i >= 0 {
		base = strings.TrimSpace(base[:i])
	}
	switch {
	case strings.HasPrefix(base, "image/"):
		return base, "image"
	case strings.HasPrefix(base, "text/"),
		base == "application/json", base == "application/xml",
		base == "application/javascript", base == "application/xhtml+xml":
		return base, "text"
	default:
		return base, "binary"
	}
}

// parseEncoding 把查询参数归一为手动编码；空与 auto 返回空串。
func parseEncoding(v string) (string, bool) {
	canon, ok := codepage.Canonical(v)
	if !ok {
		return "", true
	}
	if canon == "auto" {
		return "", false
	}
	return canon, false
}

func parsePage(offsetRaw, limitRaw string) (int, int, bool) {
	offset, limit := 0, defaultEntriesLimit
	if offsetRaw != "" {
		v, err := strconv.Atoi(offsetRaw)
		if err != nil || v < 0 {
			return 0, 0, true
		}
		offset = v
	}
	if limitRaw != "" {
		v, err := strconv.Atoi(limitRaw)
		if err != nil || v < 1 || v > maxEntriesLimit {
			return 0, 0, true
		}
		limit = v
	}
	return offset, limit, false
}

func (s *Server) fingerprintOf(first string) string {
	fp, err := fingerprint.ContentFingerprint(first)
	if err != nil {
		return ""
	}
	return fp
}

type archiveEncodingPatch struct {
	Fingerprint string `json:"fingerprint"`
	Encoding    string `json:"encoding"`
}

// handleArchiveEncoding 实现 PATCH /api/archives/encoding：按内容指纹记住
// 手动选择的编码；encoding 为 auto 或空串时清除，回到自动探测。
func (s *Server) handleArchiveEncoding(w http.ResponseWriter, r *http.Request) {
	if s.Store == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "存储服务未配置", "反馈诊断信息")
		return
	}
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return
	}
	var body archiveEncodingPatch
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求体不是合法 JSON", "检查 fingerprint 与 encoding")
		return
	}
	fp := strings.TrimSpace(body.Fingerprint)
	if !validFingerprint(fp) {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "内容指纹不合法", "使用条目列表返回的 fingerprint")
		return
	}
	canon, ok := codepage.Canonical(body.Encoding)
	if !ok {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件名编码取值不合法", "选择自动或受支持的编码")
		return
	}
	stored := canon
	if canon == "auto" {
		stored = ""
	}
	if err := s.Store.SetEncoding(strconv.Itoa(id.UID), fp, stored); err != nil {
		FailApp(w, apperr.Wrap(err, "写入编码记忆失败"))
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]string{
		"fingerprint": fp,
		"encoding":    canon,
	}})
}

// validFingerprint 检查「首卷字节数:首 1MiB SHA-256」的形态。
func validFingerprint(fp string) bool {
	size, hash, ok := strings.Cut(fp, ":")
	if !ok || size == "" || len(hash) != 64 {
		return false
	}
	for i := 0; i < len(size); i++ {
		if size[i] < '0' || size[i] > '9' {
			return false
		}
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
