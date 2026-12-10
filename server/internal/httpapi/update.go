package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/identity"
	"easyzip/internal/updater"
)

// updateWaitTimeout 是热更等待 running 任务结束的上限；超时返回 409 让管理员稍后重试。
const updateWaitTimeout = 10 * time.Minute

func (s *Server) adminReady(w http.ResponseWriter, r *http.Request) (*identity.Identity, bool) {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return nil, false
	}
	if !id.IsAdmin {
		Fail(w, http.StatusForbidden, string(apperr.CodeACLDenied), "只有管理员可以更新应用", "联系管理员")
		return nil, false
	}
	if s.Updater == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "热更新服务未启用", "反馈诊断信息")
		return nil, false
	}
	return &id, true
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.adminReady(w, r); !ok {
		return
	}
	st := s.Updater.Status()
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"current":      st.Current,
		"previous":     st.Previous,
		"builtin":      st.Builtin,
		"pending":      st.Pending,
		"canRollback":  s.Updater.CanRollback(),
		"rolledBack":   st.RolledBack,
		"rollbackFrom": st.RollbackFrom,
		"rollbackTo":   st.RollbackTo,
		"rollbackAt":   st.RollbackAt,
	}})
}

func (s *Server) handleUpdateUpload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.adminReady(w, r); !ok {
		return
	}
	if s.Jobs == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "任务服务未启用", "反馈诊断信息")
		return
	}
	path, filename, sha, err := receiveUpdate(r, s.DataDir)
	if err != nil {
		FailApp(w, err)
		return
	}
	defer os.Remove(path)

	waitCtx, cancel := context.WithTimeout(r.Context(), updateWaitTimeout)
	defer cancel()
	if err := s.Jobs.HoldDispatch(waitCtx); err != nil {
		Fail(w, http.StatusConflict, string(apperr.CodeJobStateConflict),
			"仍有任务在运行，暂不切换版本", "等待任务结束后重试")
		return
	}

	file, err := os.Open(path)
	if err != nil {
		s.Jobs.ReleaseDispatch()
		FailApp(w, apperr.Wrap(err, "读取上传文件失败"))
		return
	}
	res, err := s.Updater.Install(r.Context(), file, filename, sha)
	file.Close()
	if err != nil {
		s.Jobs.ReleaseDispatch()
		FailApp(w, err)
		return
	}
	restarting := s.RequestRestart != nil
	if restarting {
		if err := s.Updater.StartWatchdog(res.Version); err != nil {
			slog.Warn("start update watchdog", "err", err)
		}
		go func(bin string) {
			// 给响应留出写回时间；exec 会替换进程并保持 PID。
			time.Sleep(400 * time.Millisecond)
			s.RequestRestart(bin)
		}(res.Binary)
	} else {
		s.Jobs.ReleaseDispatch()
	}
	message := "已切换到 v" + res.Version + "，页面即将刷新"
	if !restarting {
		message = "已安装 v" + res.Version + "，重启应用后生效"
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"version":    res.Version,
		"previous":   res.Previous,
		"frontend":   res.Frontend,
		"restarting": restarting,
		"message":    message,
	}})
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.adminReady(w, r); !ok {
		return
	}
	res, err := s.Updater.Rollback()
	if err != nil {
		FailApp(w, err)
		return
	}
	restarting := s.RequestRestart != nil
	if restarting {
		go func(bin string) {
			time.Sleep(400 * time.Millisecond)
			s.RequestRestart(bin)
		}(res.Binary)
	}
	message := "已回滚到 v" + res.Version + "，页面即将刷新"
	if !restarting {
		message = "已回滚到 v" + res.Version + "，重启应用后生效"
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"version":    res.Version,
		"previous":   res.Previous,
		"restarting": restarting,
		"message":    message,
	}})
}

// receiveUpdate 把 multipart 中的 file 落到数据目录的临时文件，并读取可选的 sha256。
func receiveUpdate(r *http.Request, dataDir string) (path, filename, sha string, err error) {
	mr, mErr := r.MultipartReader()
	if mErr != nil {
		return "", "", "", apperr.New(apperr.CodeInvalidRequest, "请求必须是 multipart/form-data", "使用表单上传更新包")
	}
	tmpDir := filepath.Join(dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", "", "", apperr.Wrap(err, "创建临时目录失败")
	}
	f, err := os.CreateTemp(tmpDir, "update-")
	if err != nil {
		return "", "", "", apperr.Wrap(err, "创建临时文件失败")
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(f.Name())
		}
	}()

	for {
		part, pErr := mr.NextPart()
		if errors.Is(pErr, io.EOF) {
			break
		}
		if pErr != nil {
			var mbe *http.MaxBytesError
			if errors.As(pErr, &mbe) {
				return "", "", "", apperr.New(apperr.CodeInvalidRequest, "更新包超过 200MB", "缩小更新包后重试")
			}
			return "", "", "", apperr.New(apperr.CodeInvalidRequest, "上传内容解析失败", "重新上传更新包")
		}
		switch part.FormName() {
		case "sha256":
			b, readErr := io.ReadAll(io.LimitReader(part, 256))
			if readErr != nil {
				return "", "", "", apperr.Wrap(readErr, "读取 sha256 失败")
			}
			sha = strings.TrimSpace(string(b))
		case "file":
			filename = part.FileName()
			n, copyErr := io.Copy(f, io.LimitReader(part, updater.MaxUpload+1))
			if copyErr != nil {
				var mbe *http.MaxBytesError
				if errors.As(copyErr, &mbe) {
					return "", "", "", apperr.New(apperr.CodeInvalidRequest, "更新包超过 200MB", "缩小更新包后重试")
				}
				return "", "", "", apperr.Wrap(copyErr, "保存上传文件失败")
			}
			if n > updater.MaxUpload {
				return "", "", "", apperr.New(apperr.CodeInvalidRequest, "更新包超过 200MB", "缩小更新包后重试")
			}
		}
		part.Close()
	}
	if filename == "" {
		return "", "", "", apperr.New(apperr.CodeInvalidRequest, "缺少 file 字段", "选择更新包后重试")
	}
	if err := f.Sync(); err != nil {
		return "", "", "", apperr.Wrap(err, "写入上传文件失败")
	}
	return f.Name(), filename, sha, nil
}
