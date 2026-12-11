package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/identity"
	"easyzip/internal/job"
	"easyzip/internal/vault"
)

func (s *Server) jobsReady(w http.ResponseWriter, r *http.Request) (*identity.Identity, bool) {
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return nil, false
	}
	if s.Jobs == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "任务服务未启用", "反馈诊断信息")
		return nil, false
	}
	return &id, true
}

func (s *Server) handleJobsCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	var req job.SubmitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查 JSON 字段")
		return
	}
	res, err := s.Jobs.Submit(r.Context(), id.UID, req)
	if err != nil {
		FailApp(w, err)
		return
	}
	if len(res.Jobs) > 0 && res.Jobs[0].Kind == job.KindCompress {
		WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"job": res.Jobs[0]}})
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: res})
}

func (s *Server) handleJobsList(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var states []job.State
	if raw := strings.TrimSpace(q.Get("state")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			states = append(states, job.State(part))
		}
	}
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "limit 不合法", "使用正整数")
			return
		}
		limit = n
	}
	res, err := s.Jobs.List(r.Context(), id.UID, id.IsAdmin, job.ListOptions{
		States:   states,
		Cursor:   q.Get("cursor"),
		Limit:    limit,
		ScopeAll: q.Get("scope") == "all",
	})
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: res})
}

func (s *Server) handleJobGet(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Get(id.UID, r.PathValue("id"), id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: j})
}

func (s *Server) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Cancel(id.UID, r.PathValue("id"), id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: j})
}

func (s *Server) handleJobRetry(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Retry(r.Context(), id.UID, r.PathValue("id"), id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: j})
}

// handleJobDeleteSource 重试删除已完成解压任务的源文件（SPEC §6.9 / §14.5）。
func (s *Server) handleJobDeleteSource(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.RetryDeleteSource(r.Context(), id.UID, r.PathValue("id"), id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: j})
}

func (s *Server) handleJobsReorder(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	var body struct {
		Order []string `json:"order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查 order 数组")
		return
	}
	jobs, err := s.Jobs.Reorder(id.UID, body.Order)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"jobs": jobs}})
}

func (s *Server) handleJobsClearFinished(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	var body struct {
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查 scope 字段")
		return
	}
	removed, err := s.Jobs.ClearFinished(id.UID, body.Scope, id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"removed": removed}})
}

// jobsPasswordSaveError 是补密码时「任务已续跑、但存入密码库失败」的
// 非致命结果；密码已经用于任务，不应因此把整个请求判失败。
type jobsPasswordSaveError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

type jobsPasswordData struct {
	Jobs      []*job.Job             `json:"jobs"`
	Saved     *vault.Entry           `json:"saved,omitempty"`
	SaveError *jobsPasswordSaveError `json:"saveError,omitempty"`
}

func (s *Server) handleJobsPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	var body struct {
		JobIDs   []string `json:"jobIds"`
		Password string   `json:"password"`
		Save     bool     `json:"save"`
		Name     string   `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查 jobIds 与 password 字段")
		return
	}
	jobs, err := s.Jobs.SetPassword(id.UID, body.JobIDs, body.Password)
	if err != nil {
		FailApp(w, err)
		return
	}
	data := jobsPasswordData{Jobs: jobs}
	if body.Save {
		data.Saved, data.SaveError = s.saveJobPassword(id.UID, body.Name, body.Password, jobs)
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: data})
}

// saveJobPassword 把补密码用的明文写入当前用户的密码库。同名同密码视为
// 已保存；同名不同密码不覆盖，返回可展示的 saveError。
func (s *Server) saveJobPassword(uid int, name, password string, jobs []*job.Job) (*vault.Entry, *jobsPasswordSaveError) {
	if s.Vault == nil {
		return nil, &jobsPasswordSaveError{
			Code:    string(apperr.CodeInternal),
			Message: "密码库未启用",
			Hint:    "反馈诊断信息",
		}
	}
	name = strings.TrimSpace(name)
	if name == "" && len(jobs) > 0 {
		name = jobs[0].Name
	}
	if name == "" {
		name = "已保存密码"
	}
	name = truncateRunes(name, vault.MaxNameRunes)
	user := strconv.Itoa(uid)
	entry, err := s.Vault.Create(user, vault.Entry{Name: name, Password: password}, false)
	if err == nil {
		return &entry, nil
	}
	if errors.Is(err, vault.ErrPasswordExists) {
		entries, listErr := s.Vault.List(user)
		if listErr == nil {
			for i := range entries {
				if entries[i].Password == password {
					return &entries[i], nil
				}
			}
		}
	}
	if errors.Is(err, vault.ErrNameExists) {
		entries, listErr := s.Vault.List(user)
		if listErr == nil {
			for i := range entries {
				if entries[i].Name != name {
					continue
				}
				if entries[i].Password == password {
					return &entries[i], nil
				}
				return nil, &jobsPasswordSaveError{
					Code:    string(apperr.CodeInvalidRequest),
					Message: "密码库已有同名条目",
					Hint:    "换一个名称，或先在密码库中修改该条目",
				}
			}
		}
	}
	code := string(apperr.CodeInvalidRequest)
	message := "保存到密码库失败"
	var ae *apperr.Error
	if errors.As(err, &ae) {
		code = string(ae.Code)
		message = ae.Message
	}
	return nil, &jobsPasswordSaveError{
		Code:    code,
		Message: message,
		Hint:    "可稍后在密码库中手动添加",
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func (s *Server) handleAdminConcurrency(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	if !id.IsAdmin {
		Fail(w, http.StatusForbidden, string(apperr.CodeACLDenied), "只有管理员可以修改并发数", "联系管理员")
		return
	}
	var body struct {
		N int `json:"n"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查 n 字段")
		return
	}
	if err := s.Jobs.SetConcurrency(body.N); err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"n": s.Jobs.Concurrency()}})
}

func (s *Server) handleConcurrencyGet(w http.ResponseWriter, r *http.Request) {
	_, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"n": s.Jobs.Concurrency()}})
}

func (s *Server) handleFSScan(w http.ResponseWriter, r *http.Request) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return
	}
	res, err := s.Jobs.Scan(r.Context(), id.UID, r.URL.Query().Get("path"))
	if err != nil {
		FailApp(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: res})
}
