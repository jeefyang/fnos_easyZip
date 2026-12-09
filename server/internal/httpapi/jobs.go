package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/identity"
	"easyzip/internal/job"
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
