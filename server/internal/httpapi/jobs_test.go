package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"easyzip/internal/apperr"
	"easyzip/internal/job"
)

func TestJobsEndpointsRequireIdentity(t *testing.T) {
	s := newT3Server(t)
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/jobs"},
		{http.MethodPost, "/api/jobs"},
		{http.MethodGet, "/api/jobs/j_00000000000000000000000000"},
		{http.MethodPost, "/api/jobs/j_00000000000000000000000000/cancel"},
		{http.MethodPost, "/api/jobs/reorder"},
		{http.MethodPost, "/api/jobs/clear-finished"},
		{http.MethodGet, "/api/fs/scan?path=/tmp"},
		{http.MethodPut, "/api/admin/concurrency"},
		{http.MethodGet, "/api/admin/concurrency"},
	}
	for _, tc := range cases {
		rec := serveT3(s, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestJobsNotConfigured(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 body=%s", rec.Code, rec.Body.String())
	}
}

func TestJobsListEmpty(t *testing.T) {
	s := newT3Server(t)
	s.Jobs = job.NewManager(nil, nil, nil, 2)
	req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	jobs, ok := data["jobs"].([]any)
	if !ok || len(jobs) != 0 {
		t.Fatalf("data = %+v", data)
	}
}

func TestAdminConcurrency(t *testing.T) {
	s := newT3Server(t)
	s.Jobs = job.NewManager(nil, nil, nil, 2)

	req := httptest.NewRequest(http.MethodPut, "/api/admin/concurrency", strings.NewReader(`{"n":3}`))
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.Jobs.Concurrency(); got != 3 {
		t.Fatalf("concurrency = %d, want 3", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/concurrency", nil)
	setGatewayHeaders(req, "1001", "bob", "false")
	rec = serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["n"] != float64(3) {
		t.Fatalf("data = %+v", data)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/admin/concurrency", strings.NewReader(`{"n":2}`))
	setGatewayHeaders(req, "1000", "alice", "false")
	rec = serveT3(s, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", rec.Code)
	}
	env = decodeT3(t, rec)
	if env.Error == nil || env.Error.Code != string(apperr.CodeACLDenied) {
		t.Fatalf("error = %+v", env.Error)
	}
}
