package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/compress"
	"easyzip/internal/job"
	"easyzip/internal/store"
)

type httpFakeCompressor struct{}

func (httpFakeCompressor) Compress(_ context.Context, req compress.Request) (compress.Result, error) {
	return compress.Result{Dest: req.Dest}, nil
}

func newCompressHTTPManager(t *testing.T, s *Server) *job.Manager {
	t.Helper()
	st, err := store.New(s.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	m := job.NewManager(st, s.Access, nil, 1)
	m.SetCompressor(httpFakeCompressor{})
	return m
}

func compressBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestJobsCompressEnqueue(t *testing.T) {
	s := newT3Server(t)
	s.Access = authz.New(s.Guard, &fakeACL{allow: true})
	s.Jobs = newCompressHTTPManager(t, s)
	root := s.Guard.Roots()[0]
	if err := os.WriteFile(filepath.Join(root, "src.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := compressBody(t, map[string]any{
		"kind": "compress", "sources": []string{filepath.Join(root, "src.txt")},
		"dest": filepath.Join(root, "out.7z"), "format": "7z",
		"level": 5, "splitSize": 1048576, "testAfter": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/jobs", strings.NewReader(body))
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool
		Data struct {
			Job struct {
				ID     string `json:"id"`
				Kind   string `json:"kind"`
				State  string `json:"state"`
				Source []string
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.Job.ID == "" || out.Data.Job.Kind != "compress" || out.Data.Job.State != "queued" {
		t.Fatalf("data = %+v", out.Data)
	}
}

func TestJobsCompressValidation(t *testing.T) {
	s := newT3Server(t)
	s.Access = authz.New(s.Guard, &fakeACL{allow: true})
	s.Jobs = newCompressHTTPManager(t, s)
	root := s.Guard.Roots()[0]
	src := filepath.Join(root, "src.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		body string
		code apperr.Code
	}{
		{compressBody(t, map[string]any{"kind": "compress", "sources": []string{src}, "dest": filepath.Join(root, "a.gz"), "format": "gz", "splitSize": 1}), apperr.CodeSplitUnsupported},
		{compressBody(t, map[string]any{"kind": "compress", "sources": []string{src}, "dest": filepath.Join(root, "a.7z"), "format": "7z", "deleteSource": true}), apperr.CodeInvalidRequest},
		{compressBody(t, map[string]any{"kind": "compress", "sources": []string{src}, "dest": filepath.Join(root, "a.rar"), "format": "rar"}), apperr.CodeUnsupportedFormat},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/jobs", strings.NewReader(tc.body))
		setGatewayHeaders(req, "1000", "alice", "false")
		rec := serveT3(s, req)
		if rec.Code != StatusForCode(tc.code) {
			t.Errorf("body %s status = %d, want %d", tc.body, rec.Code, StatusForCode(tc.code))
			continue
		}
		env := decodeT3(t, rec)
		if env.Error == nil || env.Error.Code != string(tc.code) {
			t.Errorf("body %s error = %+v, want %s", tc.body, env.Error, tc.code)
		}
	}
}
