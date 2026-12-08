// Package httpapi 提供 HTTP 入口：统一响应信封、健康检查与静态前端。
//
// 本文件在 T1 只保留最小骨架；业务路由在 T3 起按 SPEC §9.2 增补。
package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
}

// Server 持有服务级依赖。
type Server struct {
	Version string
	DataDir string
	WwwDir  string
}

// Routes 返回服务端路由。
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.Handle("/", s.staticHandler())
	return limitBody(mux, 1<<20)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"status":  "ok",
		"version": s.Version,
	}})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"name":    "easyzip",
		"version": s.Version,
	}})
}

// staticHandler 提供前端静态文件；未命中的路径回退 index.html（SPA）。
func (s *Server) staticHandler() http.Handler {
	fs := http.FileServer(http.Dir(s.WwwDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.WwwDir == "" || !exists(filepath.Join(s.WwwDir, "index.html")) {
			Fail(w, http.StatusNotFound, "PATH_NOT_FOUND", "前端资源未安装", "请先构建 web/ 或安装 fpk")
			return
		}
		p := filepath.Join(s.WwwDir, filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/")))
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.WwwDir, "index.html"))
	})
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

// limitBody 限制 API 请求体大小，静态资源不受影响。
func limitBody(next http.Handler, max int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			r.Body = http.MaxBytesReader(w, r.Body, max)
		}
		next.ServeHTTP(w, r)
	})
}
