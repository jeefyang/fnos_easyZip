// Package engine 封装解压/压缩引擎：7zz、unrar、bsdtar，以及少量纯 Go 裸流解码。
//
// 设计约束（SPEC §5、§7.3、§13）：
//   - 引擎只通过 exec 调用，参数数组传递，不经过 shell；
//   - 密码只走 stdin，永不进入 argv；解压侧不传 -p，压缩侧用裸 -p 触发提示；
//   - 子进程环境清洗、独立进程组、取消时先 SIGTERM 再 SIGKILL；
//   - 引擎按原始字节返回文件名，编码探测与改名不在本包；
//   - 错误归因顺序：cancelled → timeout → disk-full → password-required →
//     wrong-password → missing-volume → permission → unsupported → data-error。
package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/codepage"
	"easyzip/internal/paths"
)

// Kind 是引擎标识。
type Kind string

const (
	Kind7zz    Kind = "7zz"
	KindUnrar  Kind = "unrar"
	KindBsdtar Kind = "bsdtar"
	KindNative Kind = "native"
	KindGPG    Kind = "gpg"
)

// Entry 是压缩包内的一个条目。NameRaw 保留引擎输出里的原始字节，
// JSON 序列化时由 encoding/json 编码为 base64；Name 是 UTF-8 猜测结果。
type Entry struct {
	Name       string `json:"name"`
	NameRaw    []byte `json:"nameRaw"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	PackedSize int64  `json:"packedSize,omitempty"`
	Modified   string `json:"modified,omitempty"`
	Encrypted  bool   `json:"encrypted,omitempty"`
	CRC        string `json:"crc,omitempty"`
}

// ListResult 是一次列包结果。
type ListResult struct {
	Entries    []Entry `json:"entries"`
	Encoding   string  `json:"encoding"`
	Confidence float64 `json:"confidence"`
	NeedsFix   bool    `json:"needsFix"`
}

// Progress 是引擎进度快照。Percent 为 -1 表示只有文字、没有百分比。
type Progress struct {
	Percent float64 `json:"percent"`
	Line    string  `json:"line,omitempty"`
}

// ListRequest 列出压缩包内容。
type ListRequest struct {
	Archive  string
	Password string
}

// TestRequest 测试压缩包完整性；Entries 非空时只测指定条目（密码预检）。
// Format 供压缩落名前测试半成品使用：半成品名以 .easyzip-part 结尾，
// 无法按扩展名识别格式。
type TestRequest struct {
	Archive  string
	Password string
	Entries  []string
	Format   string
	// OnProgress 只在 7zz 校验时收到输出行；压缩后的完整性测试用它
	// 刷新任务进度，避免长时间校验被看门狗误判（SPEC §7.3）。
	OnProgress func(Progress)
}

// ExtractRequest 解压请求。Encrypted 由调用方从列包结果带入；为 true 时
// 不允许回退到会先落 0 字节文件的 libarchive。
type ExtractRequest struct {
	Archive   string
	Dest      string
	Password  string
	Entries   []string
	Encrypted bool
}

// CompressRequest 压缩请求。Dest 是完整输出路径，扩展名由调用方拼好。
type CompressRequest struct {
	Sources    []string
	Dest       string
	Format     string // 7z|zip|tar|tar.gz|tar.zst 等
	Password   string
	SplitSize  string
	Level      int
	Method     string // 仅 7z/zip：lzma2|deflate，按 SPEC §7.1 互相映射
	Solid      *bool  // 仅 7z：固实压缩
	Dictionary string // 仅 7z：字典大小，如 64m
	WorkDir    string
}

// Engine 是单个引擎的统一接口。
type Engine interface {
	Kind() Kind
	List(ctx context.Context, req ListRequest) (ListResult, error)
	Test(ctx context.Context, req TestRequest) error
	Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error
	Compress(ctx context.Context, req CompressRequest, onProgress func(Progress)) error
}

// Paths 是三个外部引擎二进制的绝对路径；空串表示未找到。
type Paths struct {
	SevenZip string
	Unrar    string
	Bsdtar   string
}

// Discover 在应用根目录下寻找随包引擎。root 通常是 $TRIM_APPDEST。
// 环境变量 EASYZIP_7ZZ / EASYZIP_UNRAR / EASYZIP_BSDTAR 优先，便于开发调试。
func Discover(root string) Paths {
	p := Paths{
		SevenZip: os.Getenv("EASYZIP_7ZZ"),
		Unrar:    os.Getenv("EASYZIP_UNRAR"),
		Bsdtar:   os.Getenv("EASYZIP_BSDTAR"),
	}
	if root == "" {
		root = os.Getenv("TRIM_APPDEST")
	}
	if root == "" {
		root = "."
	}
	if p.SevenZip == "" {
		p.SevenZip = firstExisting(
			filepath.Join(root, "vendor", "7zip", "linux-x64", "7zzs"),
			filepath.Join(root, "vendor", "7zip", "linux-x64", "7zz"),
			filepath.Join(root, "7zip", "linux-x64", "7zzs"),
			filepath.Join(root, "7zip", "linux-x64", "7zz"),
			filepath.Join(root, "bin", "7zzs"),
			filepath.Join(root, "bin", "7zz"),
		)
	}
	if p.Unrar == "" {
		p.Unrar = firstExisting(
			filepath.Join(root, "vendor", "unrar", "linux-x64", "unrar"),
			filepath.Join(root, "unrar", "linux-x64", "unrar"),
			filepath.Join(root, "bin", "unrar"),
		)
	}
	if p.Bsdtar == "" {
		p.Bsdtar = firstExisting(
			filepath.Join(root, "vendor", "libarchive", "linux-x64", "bsdtar"),
			filepath.Join(root, "libarchive", "linux-x64", "bsdtar"),
			filepath.Join(root, "bin", "bsdtar"),
		)
	}
	// 开发环境：从仓库根启动时，vendor 与 server/ 同级。
	if p.SevenZip == "" || p.Unrar == "" || p.Bsdtar == "" {
		dev := filepath.Join("vendor")
		if p.SevenZip == "" {
			p.SevenZip = firstExisting(
				filepath.Join(dev, "7zip", "linux-x64", "7zzs"),
				filepath.Join(dev, "7zip", "linux-x64", "7zz"),
			)
		}
		if p.Unrar == "" {
			p.Unrar = firstExisting(filepath.Join(dev, "unrar", "linux-x64", "unrar"))
		}
		if p.Bsdtar == "" {
			p.Bsdtar = firstExisting(filepath.Join(dev, "libarchive", "linux-x64", "bsdtar"))
		}
	}
	return p
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// Manager 按格式与加密状态选择引擎，并对可回退的失败自动换下一个引擎。
type Manager struct {
	Paths    Paths
	Timeout  time.Duration
	extraEnv []string // 仅测试使用：给 shim 注入记录路径
}

// NewManager 创建路由管理器。timeout 为单次引擎调用上限，0 表示 6 小时。
func NewManager(paths Paths, timeout time.Duration) *Manager {
	if timeout <= 0 {
		timeout = 6 * time.Hour
	}
	return &Manager{Paths: paths, Timeout: timeout}
}

// Available 返回已找到的引擎路径，供诊断接口使用。
func (m *Manager) Available() Paths { return m.Paths }

func (m *Manager) sevenZip() *sevenZip {
	return &sevenZip{base: engineBase{bin: m.Paths.SevenZip, timeout: m.Timeout, extraEnv: m.extraEnv}}
}

func (m *Manager) unrar() *unrarEngine {
	return &unrarEngine{base: engineBase{bin: m.Paths.Unrar, timeout: m.Timeout, extraEnv: m.extraEnv}}
}

func (m *Manager) bsdtar() *bsdtarEngine {
	return &bsdtarEngine{base: engineBase{bin: m.Paths.Bsdtar, timeout: m.Timeout, extraEnv: m.extraEnv}}
}

func (m *Manager) native() *nativeEngine { return &nativeEngine{} }

func (m *Manager) gpg() *gpgEngine { return &gpgEngine{m: m} }

func (m *Manager) List(ctx context.Context, req ListRequest) (ListResult, error) {
	cands, err := m.route(req.Archive, m.listCandidates(req.Archive))
	if err != nil {
		return ListResult{}, err
	}
	var lastErr error
	for _, e := range cands {
		res, err := e.List(ctx, req)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !canFallback(err) {
			return ListResult{}, err
		}
	}
	if lastErr == nil {
		lastErr = unsupported(req.Archive)
	}
	return ListResult{}, lastErr
}

func (m *Manager) Test(ctx context.Context, req TestRequest) error {
	format := normalizeFormat(req.Format)
	if format == "" {
		format = archiveFormat(req.Archive)
	}
	cands, err := m.route(req.Archive, m.candidatesFor(format, req.Archive, req.Password != ""))
	if err != nil {
		return err
	}
	var lastErr error
	for _, e := range cands {
		err := e.Test(ctx, req)
		if err == nil {
			return nil
		}
		lastErr = err
		if !canFallback(err) {
			return err
		}
	}
	if lastErr == nil {
		lastErr = unsupported(req.Archive)
	}
	return lastErr
}

func (m *Manager) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	cands, err := m.route(req.Archive, m.candidates(req.Archive, req.Encrypted || req.Password != ""))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(req.Dest, 0o700); err != nil {
		return apperr.New(apperr.CodeDestNotWritable, "无法创建解压目标目录", "检查目标目录权限或磁盘状态")
	}
	var lastErr error
	for _, e := range cands {
		err := e.Extract(ctx, req, onProgress)
		if err == nil {
			return nil
		}
		lastErr = err
		if !canFallback(err) {
			return err
		}
	}
	if lastErr == nil {
		lastErr = unsupported(req.Archive)
	}
	return lastErr
}

func (m *Manager) Compress(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	format := normalizeFormat(req.Format)
	if format == "" {
		return apperr.New(apperr.CodeUnsupportedFormat, "不支持这种压缩格式", "换一种格式或检查扩展名")
	}
	if req.Dest == "" {
		return apperr.New(apperr.CodeInternal, "压缩目标为空", "请重新选择输出位置")
	}
	switch format {
	case "7z", "zip", "tar", "gz", "bz2", "xz":
		return m.sevenZip().Compress(ctx, req, onProgress)
	case "tar.gz", "tar.bz2", "tar.xz", "tar.zst":
		return m.bsdtar().Compress(ctx, req, onProgress)
	case "zst", "lz4", "br", "tar.lz4", "tar.br":
		return m.native().Compress(ctx, req, onProgress)
	default:
		return apperr.New(apperr.CodeUnsupportedFormat, "暂不支持写出这种格式", "首版压缩格式见设置页说明")
	}
}

// listCandidates 让 RAR 列表固定先用 7zz：unrar 的列表输出会截断非法 UTF-8
// 文件名，而 7zz 用私用区把原始字节带回来。其余格式与解压共用同一张映射表。
func (m *Manager) listCandidates(archive string) []Engine {
	if archiveFormat(archive) == "rar" {
		if m.Paths.SevenZip != "" {
			return []Engine{m.sevenZip(), m.unrar()}
		}
		return []Engine{m.unrar()}
	}
	return m.candidates(archive, false)
}

// route 过滤掉没有配置二进制的引擎，避免第一个引擎失败后回退到空路径，
// 把真正的归因结果覆盖成 ENGINE_MISSING。
func (m *Manager) route(archive string, cands []Engine) ([]Engine, error) {
	if len(cands) == 0 {
		return nil, unsupported(archive)
	}
	usable := cands[:0]
	for _, e := range cands {
		switch e.Kind() {
		case Kind7zz:
			if m.Paths.SevenZip == "" {
				continue
			}
		case KindUnrar:
			if m.Paths.Unrar == "" {
				continue
			}
		case KindBsdtar:
			if m.Paths.Bsdtar == "" {
				continue
			}
		}
		usable = append(usable, e)
	}
	if len(usable) == 0 {
		return nil, engineMissing()
	}
	return usable, nil
}

// candidates 返回按优先级排序的引擎。RAR5 非加密也先走 7zz（unrar 会截断
// 非法 UTF-8 名）；RAR4 非加密才把 unrar 放前面。解压才按加密状态收窄。
func (m *Manager) candidates(archive string, encrypted bool) []Engine {
	return m.candidatesFor(archiveFormat(archive), archive, encrypted)
}

func (m *Manager) candidatesFor(f, archive string, encrypted bool) []Engine {
	switch f {
	case "tar.zst":
		return []Engine{m.bsdtar()}
	case "gpg":
		return []Engine{m.gpg()}
	case "tar.lz4", "lz4":
		// Go 原生 lz4 不依赖随包 bsdtar 是否编入 liblz4，列为主引擎；
		// bsdtar 保留为兜底（SPEC §5.1，T10）。
		return []Engine{m.native(), m.bsdtar()}
	case "tar.br", "br":
		return []Engine{m.native()}
	case "zst":
		return []Engine{m.sevenZip(), m.native()}
	case "rar":
		if encrypted {
			return []Engine{m.sevenZip()}
		}
		if m.Paths.SevenZip != "" && rar5(archive) {
			return []Engine{m.sevenZip(), m.unrar()}
		}
		if m.Paths.Unrar != "" {
			return []Engine{m.unrar(), m.sevenZip()}
		}
		return []Engine{m.sevenZip()}
	case "7z", "zip":
		if encrypted {
			return []Engine{m.sevenZip()}
		}
		return []Engine{m.sevenZip(), m.bsdtar()}
	case "001", "z01", "r00":
		return []Engine{m.sevenZip()}
	case "wim", "arj":
		return []Engine{m.sevenZip()}
	case "":
		return nil
	default:
		return []Engine{m.sevenZip(), m.bsdtar()}
	}
}

func canFallback(err error) bool {
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		return true
	}
	switch ae.Code {
	case apperr.CodePasswordRequired, apperr.CodePasswordWrong,
		apperr.CodeJobCancelled, apperr.CodeDiskFull,
		apperr.CodeDestNotWritable, apperr.CodePathNotAuthorized,
		apperr.CodeACLDenied, apperr.CodeEngineFailed,
		apperr.CodeMissingVolume:
		return false
	}
	return true
}

func unsupported(archive string) error {
	return apperr.New(apperr.CodeUnsupportedFormat, "不支持这种格式", "确认文件扩展名，或换用支持的压缩格式")
}

// MayBeEncrypted 报告该压缩包格式是否可能带归档级密码。tar/gz 等流式
// 格式没有归档级密码；试库前对它们多列一次目录只会白读一遍数据。
func MayBeEncrypted(name string) bool {
	switch archiveFormat(name) {
	case "7z", "zip", "rar", "001", "gpg":
		return true
	}
	return false
}

// archiveFormat 识别逻辑格式；分卷后缀先归一化到内部格式。
func archiveFormat(name string) string {
	lower := strings.ToLower(filepath.Base(name))
	if base, ok := volumeBase(lower); ok {
		if f := formatByExt(base); f != "" {
			return f
		}
		// name.001 这类没有可识别内层扩展名的首卷交给 7zz 按内容探测。
		return "001"
	}
	return formatByExt(lower)
}

func formatByExt(lower string) string {
	switch {
	case strings.HasSuffix(lower, ".tar.zst"), strings.HasSuffix(lower, ".tzst"):
		return "tar.zst"
	case strings.HasSuffix(lower, ".tar.lz4"):
		return "tar.lz4"
	case strings.HasSuffix(lower, ".tar.br"), strings.HasSuffix(lower, ".tbr"):
		return "tar.br"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"), strings.HasSuffix(lower, ".tbz"):
		return "tar.bz2"
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return "tar.xz"
	case strings.HasSuffix(lower, ".tar"):
		return "tar"
	case strings.HasSuffix(lower, ".7z"):
		return "7z"
	case strings.HasSuffix(lower, ".zip"), strings.HasSuffix(lower, ".zipx"):
		return "zip"
	case strings.HasSuffix(lower, ".rar"):
		return "rar"
	case strings.HasSuffix(lower, ".cab"):
		return "cab"
	case strings.HasSuffix(lower, ".iso"):
		return "iso"
	case strings.HasSuffix(lower, ".lzh"), strings.HasSuffix(lower, ".lha"):
		return "lzh"
	case strings.HasSuffix(lower, ".cpio"):
		return "cpio"
	case strings.HasSuffix(lower, ".rpm"):
		return "rpm"
	case strings.HasSuffix(lower, ".deb"):
		return "deb"
	case strings.HasSuffix(lower, ".xar"):
		return "xar"
	case strings.HasSuffix(lower, ".arj"):
		return "arj"
	case strings.HasSuffix(lower, ".wim"):
		return "wim"
	case strings.HasSuffix(lower, ".gpg"), strings.HasSuffix(lower, ".pgp"), strings.HasSuffix(lower, ".asc"):
		return "gpg"
	case strings.HasSuffix(lower, ".gz"):
		return "gz"
	case strings.HasSuffix(lower, ".bz2"):
		return "bz2"
	case strings.HasSuffix(lower, ".xz"):
		return "xz"
	case strings.HasSuffix(lower, ".zst"):
		return "zst"
	case strings.HasSuffix(lower, ".lz4"):
		return "lz4"
	case strings.HasSuffix(lower, ".br"):
		return "br"
	}
	return ""
}

// volumeBase 把首卷名还原成内层名，并报告它是不是分卷。
// 支持 name.001、name.7z.001、name.zip.001、name.z01、name.rar.r00；
// name.part1.rar 的内层名本来就是 .rar，无需特殊处理。
func volumeBase(lower string) (string, bool) {
	ext := filepath.Ext(lower)
	if len(ext) < 2 {
		return lower, false
	}
	body := ext[1:]
	base := strings.TrimSuffix(lower, ext)
	switch {
	case allDigits(body) && len(body) >= 3:
		return base, true
	case len(body) >= 3 && (body[0] == 'z' || body[0] == 'r') && allDigits(body[1:]):
		if body[0] == 'z' {
			if strings.HasSuffix(base, ".zip") {
				return base, true
			}
			return base + ".zip", true
		}
		if strings.HasSuffix(base, ".rar") {
			return base, true
		}
		return base + ".rar", true
	}
	return lower, false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// isVolumeName 判断是否分卷（含首卷与后续卷），用于缺卷归因。
func isVolumeName(name string) bool {
	lower := strings.ToLower(filepath.Base(name))
	_, ok := volumeBase(lower)
	return ok
}

// rarVersion 读 magic 判断 RAR4/RAR5；读不到时返回 0。
func rar5(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [8]byte
	if _, err := f.Read(b[:]); err != nil {
		return false
	}
	return string(b[:]) == "Rar!\x1a\x07\x01\x00"
}

func normalizeFormat(f string) string {
	f = strings.ToLower(strings.TrimSpace(f))
	f = strings.TrimPrefix(f, ".")
	switch f {
	case "tgz":
		return "tar.gz"
	case "tbz", "tbz2":
		return "tar.bz2"
	case "txz":
		return "tar.xz"
	case "tzst":
		return "tar.zst"
	case "gzip":
		return "gz"
	case "bzip2":
		return "bz2"
	case "zipx":
		return "zip"
	}
	return f
}

// guessNames 用原始字节列表做一次编码判定。stem 是包名主干的原始字节，
// 只在条目名打分平票时参与联合投票（SPEC §6.7）。
func guessNames(raws [][]byte, stem []byte) ListResult {
	det := codepage.Analyze(raws, stem, "")
	return ListResult{Encoding: det.Encoding, Confidence: det.Confidence, NeedsFix: det.NeedsFix}
}

func decodeNames(entries []Entry, archive string) ListResult {
	raws := make([][]byte, 0, len(entries))
	for _, e := range entries {
		raws = append(raws, e.NameRaw)
	}
	stem := []byte(paths.PackageStem(archive))
	res := guessNames(raws, stem)
	enc := codepage.DisplayEncoding(res.Encoding, res.Confidence)
	for i := range entries {
		entries[i].Name = codepage.DisplayName(entries[i].NameRaw, enc)
	}
	res.Entries = entries
	return res
}
