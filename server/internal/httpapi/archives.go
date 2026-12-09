package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/codepage"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
	"easyzip/internal/fingerprint"
	"easyzip/internal/identity"
)

// maxEntriesLimit 是单页条目数上限；UI 首屏只要一百多条。
const (
	defaultEntriesLimit = 200
	maxEntriesLimit     = 1000
)

// ArchiveEngine 是条目列表需要的最小引擎接口，*engine.Manager 直接满足。
type ArchiveEngine interface {
	List(ctx context.Context, req engine.ListRequest) (engine.ListResult, error)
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

// handleArchiveEntries 实现 SPEC §9.2 的条目列表。编码相关字段与预览共用：
// nameRaw/nameDisplay 逐条返回，encodingDetected/confidence/needsFix/
// encodingManual 是整包判定结果。
func (s *Server) handleArchiveEntries(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "引擎未配置", "反馈诊断信息")
		return
	}
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return
	}
	q := r.URL.Query()
	rawPath := q.Get("path")
	if strings.TrimSpace(rawPath) == "" {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "缺少压缩包路径", "选择一个压缩包")
		return
	}
	real, err := s.authorize(r.Context(), authz.OpRead, rawPath)
	if err != nil {
		FailApp(w, err)
		return
	}
	group, err := extract.ResolveGroup(real[0])
	if err != nil {
		FailApp(w, err)
		return
	}
	// 列表可能跨卷读取，与解压一致：成员全部可读才放行。
	if s.Access == nil {
		Fail(w, http.StatusForbidden, string(apperr.CodeACLDenied), "没有权限执行此操作", "请重新授权目录")
		return
	}
	if _, err := s.Access.Check(r.Context(), id.UID, authz.OpRead, group.Members...); err != nil {
		FailApp(w, err)
		return
	}

	manual, bad := parseEncoding(q.Get("encoding"))
	if bad {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件名编码取值不合法", "选择自动或受支持的编码")
		return
	}
	uidKey := strconv.Itoa(id.UID)
	fp := s.fingerprintOf(group.First)
	if manual == "" && s.Store != nil {
		if meta, err := s.Store.LoadArchiveMeta(uidKey); err == nil {
			if enc, found := meta.LookupEncoding(fp); found {
				if canon, ok := codepage.Canonical(enc); ok && canon != "auto" {
					manual = canon
				}
			}
		}
	}

	res, err := s.Engine.List(r.Context(), engine.ListRequest{
		Archive:  group.First,
		Password: q.Get("password"),
	})
	if err != nil {
		FailApp(w, err)
		return
	}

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
	} else if res.Encoding != "" && res.Encoding != "utf-8" && res.Confidence >= codepage.SuspectThreshold {
		enc = res.Encoding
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
