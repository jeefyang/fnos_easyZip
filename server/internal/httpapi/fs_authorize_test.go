package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzip/internal/paths"
)

func TestFSAuthorizeRegistersPickedPath(t *testing.T) {
	s := newT3Server(t)
	root := t.TempDir()
	file := filepath.Join(root, "a.7z")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Guard = paths.NewGuard([]string{root})
	body, _ := json.Marshal(map[string]any{"paths": []string{file}})
	req := httptest.NewRequest(http.MethodPost, "/api/fs/authorize", strings.NewReader(string(body)))
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data fsAuthorizeData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data.Registered) != 1 || len(got.Data.Rejected) != 0 {
		t.Fatalf("data = %+v", got.Data)
	}
	real, _ := filepath.EvalSymlinks(file)
	if got.Data.Registered[0] != real {
		t.Fatalf("registered = %q, want %q", got.Data.Registered[0], real)
	}
}

func TestFSAuthorizeRejectsOutsidePath(t *testing.T) {
	s := newT3Server(t)
	outside := filepath.Join(t.TempDir(), "x.7z")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"paths": []string{outside}})
	req := httptest.NewRequest(http.MethodPost, "/api/fs/authorize", strings.NewReader(string(body)))
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data fsAuthorizeData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data.Registered) != 0 || len(got.Data.Rejected) != 1 {
		t.Fatalf("data = %+v", got.Data)
	}
}

func TestFSAuthorizeRequiresIdentityAndPaths(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodPost, "/api/fs/authorize", strings.NewReader(`{"paths":["/tmp/a"]}`))
	if rec := serveT3(s, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no identity status = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/fs/authorize", strings.NewReader(`{"paths":[]}`))
	setGatewayHeaders(req, "1000", "alice", "false")
	if rec := serveT3(s, req); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty paths status = %d", rec.Code)
	}
}

func TestUnderUserHome(t *testing.T) {
	cases := []struct {
		path string
		uid  int
		want bool
	}{
		{"/vol3/1000/big_sata01", 1000, true},
		{"/vol1/1000", 1000, true},
		{"/vol1/1001/x", 1000, false},
		{"/etc/passwd", 1000, false},
		{"/vol1/1000", 0, false},
	}
	for _, tt := range cases {
		if got := underUserHome(tt.path, tt.uid); got != tt.want {
			t.Errorf("underUserHome(%q, %d) = %v, want %v", tt.path, tt.uid, got, tt.want)
		}
	}
}
