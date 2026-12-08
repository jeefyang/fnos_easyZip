package httpapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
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
