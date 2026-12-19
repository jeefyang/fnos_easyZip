package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/extract"
	"easyzip/internal/job"
	"easyzip/internal/store"
	"easyzip/internal/vault"
)

type pwTestAccess struct{}

func (pwTestAccess) Check(_ context.Context, _ int, _ authz.Operation, paths ...string) ([]string, error) {
	return paths, nil
}

func (pwTestAccess) CheckPaths(_ context.Context, _ int, _ authz.Operation, paths ...string) ([]authz.PathResult, error) {
	out := make([]authz.PathResult, len(paths))
	for i, p := range paths {
		out[i] = authz.PathResult{Path: p}
	}
	return out, nil
}

func (pwTestAccess) CheckAccess(_ context.Context, _ int, readPaths, writePaths []string) ([]authz.PathResult, []authz.PathResult, error) {
	read := make([]authz.PathResult, len(readPaths))
	for i, p := range readPaths {
		read[i] = authz.PathResult{Path: p}
	}
	write := make([]authz.PathResult, len(writePaths))
	for i, p := range writePaths {
		write[i] = authz.PathResult{Path: p}
	}
	return read, write, nil
}

type pwTestExtractor struct {
	group extract.Group
}

func (e *pwTestExtractor) Analyze(context.Context, int, string) (extract.Group, error) {
	return e.group, nil
}

func (e *pwTestExtractor) ResolveGroup(string) (extract.Group, error) { return e.group, nil }

func (e *pwTestExtractor) SnapshotGroup(*extract.Group) error { return nil }

func (e *pwTestExtractor) ResolveBase(_ context.Context, _ int, dest, first string) (string, error) {
	if dest != "" {
		return dest, nil
	}
	return filepath.Dir(first), nil
}

func (e *pwTestExtractor) DeleteSource(context.Context, int, extract.Group) ([]string, []extract.Warning, error) {
	return nil, nil, nil
}

func (e *pwTestExtractor) Extract(_ context.Context, req extract.Request) (extract.Result, error) {
	if req.Password != "pw" {
		return extract.Result{}, apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码")
	}
	return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
}

func waitJobState(t *testing.T, m *job.Manager, uid int, id string, want job.State) *job.Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		j, err := m.Get(uid, id, false)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if j.State == want {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job state = %s, want %s", j.State, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestJobsPasswordEndpoint(t *testing.T) {
	base := t.TempDir()
	st, err := store.New(filepath.Join(base, "data"))
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(base, "a.7z")
	svc := &pwTestExtractor{group: extract.Group{
		First:       first,
		Members:     []string{first},
		Total:       1,
		PackageName: "a",
	}}
	const uid = 1000
	m := job.NewManager(st, pwTestAccess{}, svc, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	sub, err := m.Submit(ctx, uid, job.SubmitRequest{
		Kind:  "extract",
		Items: []job.Item{{Path: first}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sub.Jobs[0].ID
	waitJobState(t, m, uid, id, job.StateWaitingPassword)

	s := newT3Server(t)
	s.Jobs = m
	s.Vault = vault.New(st)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/jobs/password", strings.NewReader(body))
		setGatewayHeaders(req, "1000", "alice", "false")
		return serveT3(s, req)
	}

	rec := post(`{"jobIds":["` + id + `"],"password":"pw","save":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	jobs, _ := data["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %+v", data["jobs"])
	}
	if got := jobs[0].(map[string]any)["state"]; got != string(job.StateQueued) {
		t.Fatalf("state = %v, want queued", got)
	}
	saved, _ := data["saved"].(map[string]any)
	if saved == nil || saved["password"] != "pw" || saved["id"] == "" {
		t.Fatalf("saved = %+v", data["saved"])
	}
	if data["saveError"] != nil {
		t.Fatalf("saveError = %+v", data["saveError"])
	}
	waitJobState(t, m, uid, id, job.StateDone)

	// 同一密码再次保存视为已保存，不重复创建。
	rec = post(`{"jobIds":["` + id + `"],"password":"pw","save":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("same entry status = %d body=%s", rec.Code, rec.Body.String())
	}
	env = decodeT3(t, rec)
	data, _ = env.Data.(map[string]any)
	if data["saveError"] != nil || data["saved"] == nil {
		t.Fatalf("same entry data = %+v", data)
	}
	if again, _ := data["saved"].(map[string]any); again["id"] != saved["id"] {
		t.Fatalf("duplicate save should return the same entry: %+v vs %+v", again, saved)
	}

	// 相同任务名、不同密码现在按密码去重后新增条目。
	rec = post(`{"jobIds":["` + id + `"],"password":"other","save":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second password status = %d body=%s", rec.Code, rec.Body.String())
	}
	env = decodeT3(t, rec)
	data, _ = env.Data.(map[string]any)
	if data["saveError"] != nil {
		t.Fatalf("second password saveError = %+v", data["saveError"])
	}
	if second, _ := data["saved"].(map[string]any); second == nil || second["password"] != "other" || second["id"] == saved["id"] {
		t.Fatalf("second saved = %+v", data["saved"])
	}
	if jobs, _ := data["jobs"].([]any); len(jobs) != 0 {
		t.Fatalf("jobs = %+v, want empty for done job", jobs)
	}

	for _, body := range []string{
		`{"jobIds":[],"password":"pw"}`,
		`{"jobIds":["` + id + `"],"password":""}`,
	} {
		rec = post(body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d, want 400", body, rec.Code)
		}
	}

	rec = serveT3(s, httptest.NewRequest(http.MethodPost, "/api/jobs/password", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", rec.Code)
	}
}
