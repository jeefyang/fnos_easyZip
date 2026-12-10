package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/identity"
)

// authorize 把「已认证身份 + 授权根 + checkUserACL」串成业务路由可复用的判定入口。
// 任何错误都由调用方 FailApp，绝不 fail-open（SPEC §11.2）。
func (s *Server) authorize(ctx context.Context, op authz.Operation, rawPaths ...string) ([]string, error) {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if s.Access == nil {
		return nil, apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", "请重新授权目录")
	}
	return s.Access.Check(ctx, id.UID, op, rawPaths...)
}

type fsEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsDir    bool   `json:"isDir"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

type fsListData struct {
	Path    string    `json:"path"`
	Entries []fsEntry `json:"entries"`
}

// handleFSList 实现 SPEC §9.2 的目录浏览；路径先过授权链再读盘。
func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	real, err := s.authorize(r.Context(), authz.OpRead, r.URL.Query().Get("path"))
	if err != nil {
		FailApp(w, err)
		return
	}
	dir := real[0]
	st, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			FailApp(w, apperr.NotFound())
			return
		}
		if os.IsPermission(err) {
			FailApp(w, apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", "请重新授权目录"))
			return
		}
		FailApp(w, apperr.Wrap(err, "读取目录失败"))
		return
	}
	if !st.IsDir() {
		FailApp(w, apperr.New(apperr.CodePathNotFound, "该路径不是目录", "请选择目录"))
		return
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			FailApp(w, apperr.NotFound())
			return
		}
		if os.IsPermission(err) {
			FailApp(w, apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", "请重新授权目录"))
			return
		}
		FailApp(w, apperr.Wrap(err, "读取目录失败"))
		return
	}
	entries := make([]fsEntry, 0, len(items))
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			continue
		}
		entries = append(entries, fsEntry{
			Name:     item.Name(),
			Path:     filepath.Join(dir, item.Name()),
			IsDir:    item.IsDir(),
			Size:     info.Size(),
			Modified: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: fsListData{Path: dir, Entries: entries}})
}

type fsAuthorizeRequest struct {
	Paths []string `json:"paths"`
}

type fsAuthorizeData struct {
	Registered        []string `json:"registered"`
	Rejected          []string `json:"rejected"`
	AccessibleFolders []string `json:"accessibleFolders"`
}

// handleFSAuthorize 登记官方文件选择器返回的路径。平台 ACL 明确拒绝的路径不登记；
// 平台接口不可用时退回「授权根 + 用户主目录」检查，与 100zip 的宿主选择器模型一致。
func (s *Server) handleFSAuthorize(w http.ResponseWriter, r *http.Request) {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return
	}
	if s.Guard == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "路径授权未配置", "反馈诊断信息")
		return
	}
	var req fsAuthorizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求体不是合法 JSON", "检查 paths 字段")
		return
	}
	if len(req.Paths) == 0 || len(req.Paths) > 100 {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "paths 数量不合法", "一次登记 1–100 个路径")
		return
	}

	realPaths := make([]string, len(req.Paths))
	valid := make([]bool, len(req.Paths))
	for i, raw := range req.Paths {
		p := strings.TrimSpace(raw)
		if p == "" || strings.ContainsRune(p, 0) || !filepath.IsAbs(p) {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Clean(p))
		if err != nil {
			continue
		}
		realPaths[i] = real
		valid[i] = true
	}

	readable := map[string]bool{}
	denied := map[string]bool{}
	if s.Platform != nil && s.Platform.Configured() {
		query := make([]string, 0, len(req.Paths))
		for i := range req.Paths {
			if valid[i] {
				query = append(query, realPaths[i])
			}
		}
		if acls, err := s.Platform.CheckUserACL(r.Context(), id.UID, query); err == nil {
			for _, acl := range acls {
				key := filepath.Clean(acl.Path)
				if acl.Readable {
					readable[key] = true
				} else {
					denied[key] = true
				}
			}
		}
	}

	registered := make([]string, 0, len(req.Paths))
	rejected := make([]string, 0, len(req.Paths))
	seen := make(map[string]bool, len(req.Paths))
	for i, raw := range req.Paths {
		if !valid[i] {
			rejected = append(rejected, raw)
			continue
		}
		real := realPaths[i]
		if denied[real] {
			rejected = append(rejected, raw)
			continue
		}
		if !readable[real] && !s.Guard.UnderRoot(real) && !underUserHome(real, id.UID) {
			rejected = append(rejected, raw)
			continue
		}
		real, err := s.Guard.AllowPath(real)
		if err != nil {
			rejected = append(rejected, raw)
			continue
		}
		if !seen[real] {
			seen[real] = true
			registered = append(registered, real)
		}
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: fsAuthorizeData{
		Registered:        registered,
		Rejected:          rejected,
		AccessibleFolders: s.Guard.Roots(),
	}})
}

// underUserHome 判断路径是否位于 fnOS 的 /vol<N>/<uid> 用户主目录下。
func underUserHome(p string, uid int) bool {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(p)), "/")
	return len(parts) >= 3 && strings.HasPrefix(parts[1], "vol") && parts[2] == strconv.Itoa(uid)
}
