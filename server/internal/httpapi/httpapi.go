// Package httpapi 提供 HTTP 入口：统一响应信封、身份、授权判定链、健康检查与静态前端。
//
// 通道只允许 unix socket（SPEC §9.1、§11）；开发模式可监听回环 TCP，
// 但 TCP 上绝不采信 X-Trim-* 头，只使用显式的 --dev-user 合成身份。
package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/identity"
	"easyzip/internal/job"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
	"easyzip/internal/store"
	"easyzip/internal/updater"
	"easyzip/internal/vault"
)

const (
	// DefaultGatewayPrefix 是飞牛应用网关转发时附加的路径前缀。
	DefaultGatewayPrefix = "/app/easyzip"
	maxAPIBody           = 1 << 20
	maxVaultImportBody   = 12 << 20
	maxUpdateBody        = updater.MaxUpload + (1 << 20)
)

// Envelope 是全部接口的统一响应信封（SPEC §9.1）。
type Envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
}

// Error 是信封内的错误对象。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Server 持有服务级依赖。
type Server struct {
	Version string
	DataDir string
	WwwDir  string

	// TrustGatewayHeaders 只有 unix socket 监听器才应设为 true（SPEC §11.1）。
	TrustGatewayHeaders bool
	// DevIdentity 是开发模式合成的身份；只在 TCP 且 TrustGatewayHeaders=false 时生效。
	DevIdentity *identity.Identity

	// Users 负责 users/<uid> 初始化；Access 供后续业务路由做路径 + ACL 判定。
	Users  *authz.UserDirs
	Access *authz.Authorizer
	Guard  *paths.Guard

	// Platform 用于 /api/context 读取当前用户的授权目录。
	Platform *platform.Client

	// Jobs 是任务队列；未配置时任务端点返回 503。
	Jobs *job.Manager

	// Engine 供 /api/archives/entries 列条目；Store 供编码记忆读写。
	Engine ArchiveEngine
	Store  *store.Store

	// Vault 是每用户密码库；未配置时不注册相关路由。
	Vault *vault.Service

	// Updater 负责热更上传、版本指针与回滚；未配置时不注册管理端点。
	Updater *updater.Service
	// RequestRestart 由主进程注入，用于 exec 新二进制；nil 表示安装后需手动重启。
	RequestRestart func(binary string)

	GatewayPrefix string
	StartedAt     time.Time
}

// Routes 返回服务端路由。
//
// 这里只注册骨架票自身拥有的端点；§9.2 其余端点由密码库、解压、队列、压缩、
// 设置等实现票在各自 PR 里注册。未注册的 /api 路径统一返回 404 信封，避免
// 用 501 占位码污染前端契约。
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.HandleFunc("GET /api/context", s.handleContext)
	mux.HandleFunc("GET /api/prefs", s.handlePrefsGet)
	mux.HandleFunc("PUT /api/prefs", s.handlePrefsPut)
	mux.HandleFunc("GET /api/fs/list", s.handleFSList)
	mux.HandleFunc("GET /api/fs/scan", s.handleFSScan)
	mux.HandleFunc("POST /api/fs/authorize", s.handleFSAuthorize)
	mux.HandleFunc("GET /api/archives/entries", s.handleArchiveEntries)
	mux.HandleFunc("GET /api/archives/preview", s.handleArchivePreview)
	mux.HandleFunc("PATCH /api/archives/encoding", s.handleArchiveEncoding)
	mux.HandleFunc("POST /api/jobs", s.handleJobsCreate)
	mux.HandleFunc("GET /api/jobs", s.handleJobsList)
	mux.HandleFunc("POST /api/jobs/password", s.handleJobsPassword)
	mux.HandleFunc("POST /api/jobs/reorder", s.handleJobsReorder)
	mux.HandleFunc("POST /api/jobs/clear-finished", s.handleJobsClearFinished)
	mux.HandleFunc("GET /api/jobs/{id}", s.handleJobGet)
	mux.HandleFunc("GET /api/jobs/{id}/encoding", s.handleEncodingPlan)
	mux.HandleFunc("POST /api/jobs/{id}/encoding", s.handleEncodingApply)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleJobCancel)
	mux.HandleFunc("POST /api/jobs/{id}/retry", s.handleJobRetry)
	mux.HandleFunc("POST /api/jobs/{id}/delete-source", s.handleJobDeleteSource)
	mux.HandleFunc("PUT /api/admin/concurrency", s.handleAdminConcurrency)
	mux.HandleFunc("GET /api/admin/concurrency", s.handleConcurrencyGet)
	if s.Updater != nil {
		mux.HandleFunc("GET /api/admin/update", s.handleUpdateStatus)
		mux.HandleFunc("POST /api/admin/update", s.handleUpdateUpload)
		mux.HandleFunc("POST /api/admin/rollback", s.handleRollback)
	}
	if s.Vault != nil {
		mux.HandleFunc("GET /api/vault", s.handleVaultList)
		mux.HandleFunc("POST /api/vault", s.handleVaultCreate)
		mux.HandleFunc("DELETE /api/vault/{id}", s.handleVaultDelete)
		mux.HandleFunc("POST /api/vault/import", s.handleVaultImport)
		mux.HandleFunc("GET /api/vault/export", s.handleVaultExport)
	}
	mux.HandleFunc("GET /api/diagnostics", s.handleDiagnostics)
	mux.HandleFunc("/api", s.handleAPINotFound)
	mux.HandleFunc("/api/", s.handleAPINotFound)
	mux.Handle("/", s.staticHandler())

	h := s.authenticate(mux)
	h = limitBody(h)
	h = withRecover(h)
	return stripGatewayPrefix(h, s.gatewayPrefix())
}

func (s *Server) gatewayPrefix() string {
	if strings.TrimSpace(s.GatewayPrefix) == "" {
		return DefaultGatewayPrefix
	}
	return strings.TrimRight(s.GatewayPrefix, "/")
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"status":  "ok",
		"version": s.Version,
	}})
}

func (s *Server) handleInfo(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"name":    "easyzip",
		"version": s.Version,
	}})
}

type contextVersion struct {
	App string `json:"app"`
	OS  string `json:"os"`
}

type contextData struct {
	UID               int            `json:"uid"`
	Username          string         `json:"username"`
	IsAdmin           bool           `json:"isAdmin"`
	AccessibleFolders []string       `json:"accessibleFolders"`
	Version           contextVersion `json:"version"`
	Warning           string         `json:"warning,omitempty"`
}

func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return
	}

	folders := make([]string, 0)
	warning := ""
	if s.Platform != nil && s.Platform.Configured() {
		list, err := s.Platform.AccessibleFolders(r.Context(), id.UID)
		if err != nil {
			slog.Warn("platform accessible folders", "uid", id.UID, "err", err)
			warning = "平台授权目录暂时不可用"
		} else {
			folders = append(folders, list...)
		}
	} else {
		warning = "平台授权接口未配置，未返回授权目录"
	}
	// 官方选择器登记过的目录也回给前端，供自定义浏览器在平台接口不可用时起步。
	if s.Guard != nil {
		seen := make(map[string]bool, len(folders))
		for _, folder := range folders {
			seen[folder] = true
		}
		for _, root := range s.Guard.Roots() {
			if seen[root] {
				continue
			}
			if st, err := os.Stat(root); err == nil && st.IsDir() {
				seen[root] = true
				folders = append(folders, root)
			}
		}
	}

	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: contextData{
		UID:               id.UID,
		Username:          id.Username,
		IsAdmin:           id.IsAdmin,
		AccessibleFolders: folders,
		Version:           contextVersion{App: s.Version, OS: runtime.GOOS},
		Warning:           warning,
	}})
}

type diagnosticsData struct {
	GeneratedAt           string   `json:"generatedAt"`
	Version               string   `json:"version"`
	GOOS                  string   `json:"goos"`
	GOARCH                string   `json:"goarch"`
	UID                   int      `json:"uid"`
	Username              string   `json:"username"`
	IsAdmin               bool     `json:"isAdmin"`
	UserDir               string   `json:"userDir,omitempty"`
	DataDir               string   `json:"dataDir,omitempty"`
	WwwDir                string   `json:"wwwDir,omitempty"`
	TrustedGatewayHeaders bool     `json:"trustedGatewayHeaders"`
	PlatformConfigured    bool     `json:"platformConfigured"`
	UptimeSeconds         int64    `json:"uptimeSeconds"`
	AuthorizedRoots       []string `json:"authorizedRoots,omitempty"`
	LogTail               string   `json:"logTail,omitempty"`
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return
	}
	started := s.StartedAt
	var uptime int64
	if !started.IsZero() {
		uptime = int64(time.Since(started).Seconds())
		if uptime < 0 {
			uptime = 0
		}
	}
	data := diagnosticsData{
		GeneratedAt:           time.Now().UTC().Format(time.RFC3339),
		Version:               s.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		UID:                   id.UID,
		Username:              id.Username,
		IsAdmin:               id.IsAdmin,
		DataDir:               s.DataDir,
		WwwDir:                s.WwwDir,
		TrustedGatewayHeaders: s.TrustGatewayHeaders,
		PlatformConfigured:    s.Platform != nil && s.Platform.Configured(),
		UptimeSeconds:         uptime,
		LogTail:               s.logTail(),
	}
	if s.Users != nil {
		data.UserDir = s.Users.Path(id.UID)
	}
	if id.IsAdmin && s.Guard != nil {
		data.AuthorizedRoots = s.Guard.Roots()
	}
	// 诊断包允许下载；日志与诊断内容按 SPEC §10.2 不脱敏。
	w.Header().Set("Content-Disposition", `attachment; filename="easyzip-diagnostics.json"`)
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: data})
}

func (s *Server) handleAPINotFound(w http.ResponseWriter, _ *http.Request) {
	Fail(w, http.StatusNotFound, string(apperr.CodePathNotFound), "接口不存在", "请升级应用或检查请求路径")
}

// authenticate 只对 /api 子树要求身份；静态资源与 healthz 保持公开。
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAPIPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		id, herr := s.identify(r)
		if herr != nil {
			code := apperr.CodeAuthRequired
			if herr.Status == http.StatusBadRequest {
				code = apperr.CodeInvalidRequest
			}
			Fail(w, herr.Status, string(code), herr.Message, herr.Hint)
			return
		}
		if id.AdminInvalid {
			slog.Warn("invalid X-Trim-Isadmin, treating as false", "uid", id.UID, "value", r.Header.Get(identity.HeaderIsAdmin))
		}
		if s.Users != nil {
			if _, err := s.Users.Ensure(id.UID); err != nil {
				slog.Error("ensure user dir", "uid", id.UID, "err", err)
				FailApp(w, apperr.Wrap(err, "初始化用户目录失败"))
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(identity.WithContext(r.Context(), id)))
	})
}

func (s *Server) identify(r *http.Request) (identity.Identity, *identity.HeaderError) {
	if s.TrustGatewayHeaders {
		return identity.ParseHeaders(r.Header)
	}
	if s.DevIdentity != nil && s.DevIdentity.UID > 0 {
		return *s.DevIdentity, nil
	}
	return identity.Identity{}, &identity.HeaderError{
		Status:  http.StatusUnauthorized,
		Message: "缺少身份信息",
		Hint:    "请从飞牛桌面打开本应用",
	}
}

func isAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/")
}

// stripGatewayPrefix 同时兼容网关地址 /app/easyzip/... 与本地直连。
func stripGatewayPrefix(next http.Handler, prefix string) http.Handler {
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == prefix:
			r.URL.Path = "/"
			r.URL.RawPath = ""
		case strings.HasPrefix(p, prefix+"/"):
			r.URL.Path = strings.TrimPrefix(p, prefix)
			r.URL.RawPath = ""
		}
		next.ServeHTTP(w, r)
	})
}

func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("http handler panic", "path", r.URL.Path, "panic", rec)
				Fail(w, http.StatusInternalServerError, string(apperr.CodeInternal), "服务器内部错误", "请提交诊断信息")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// staticHandler 提供前端静态文件；未命中的路径回退 index.html（SPA）。
func (s *Server) staticHandler() http.Handler {
	fs := http.FileServer(http.Dir(s.WwwDir))
	index := filepath.Join(s.WwwDir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.WwwDir == "" || !exists(index) {
			Fail(w, http.StatusNotFound, string(apperr.CodePathNotFound), "前端资源未安装", "请先构建 web/ 或安装 fpk")
			return
		}
		// 统一把反斜杠当分隔符，避免 Windows 上 filepath.Join 被 ..\\ 逃出 WwwDir。
		rel := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(r.URL.Path, "\\", "/")), "/")
		p := filepath.Join(s.WwwDir, filepath.FromSlash(rel))
		if !insideDir(s.WwwDir, p) {
			Fail(w, http.StatusNotFound, string(apperr.CodePathNotFound), "路径不存在", "请检查地址")
			return
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, index)
	})
}

// insideDir 判断 p 是否仍在 dir 内（词法检查，配合 path.Clean 使用）。
func insideDir(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func (s *Server) logTail() string {
	if s.DataDir == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(s.DataDir, "logs", "app.log"))
	if err != nil {
		return ""
	}
	defer f.Close()
	const max = 32 << 10
	if st, err := f.Stat(); err == nil && st.Size() > max {
		_, _ = f.Seek(-max, io.SeekEnd)
	}
	b, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return ""
	}
	return string(b)
}

func exists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// WriteJSON 按信封写回 JSON。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Fail 写回错误信封。
func Fail(w http.ResponseWriter, status int, code, message, hint string) {
	WriteJSON(w, status, Envelope{OK: false, Error: &Error{Code: code, Message: message, Hint: hint}})
}

// limitBody 限制 API 请求体大小，静态资源不受影响。密码库导入放宽到 12MB，
// 以容纳 multipart 开销；单个文件仍由端点限制为 10MB。热更上传放宽到 200MB。
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			limit := int64(maxAPIBody)
			if r.URL.Path == "/api/vault/import" {
				limit = maxVaultImportBody
			}
			if r.URL.Path == "/api/admin/update" {
				limit = maxUpdateBody
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}
