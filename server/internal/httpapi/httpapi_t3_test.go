package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/identity"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
)

func newT3Server(t *testing.T) *Server {
	t.Helper()
	base := t.TempDir()
	data := filepath.Join(base, "data")
	www := filepath.Join(base, "www")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(www, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return &Server{
		Version:             "test",
		DataDir:             data,
		WwwDir:              www,
		TrustGatewayHeaders: true,
		Users:               authz.NewUserDirs(data),
		Guard:               paths.NewGuard([]string{root}),
		StartedAt:           time.Now(),
	}
}

func setGatewayHeaders(r *http.Request, uid, name, admin string) {
	r.Header.Set(identity.HeaderUID, uid)
	r.Header.Set(identity.HeaderUsername, name)
	r.Header.Set(identity.HeaderIsAdmin, admin)
}

func serveT3(s *Server, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, r)
	return rec
}

func decodeT3(t *testing.T, rec *httptest.ResponseRecorder) Envelope {
	t.Helper()
	var env Envelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	return env
}

func TestT3APIRoutesRequireIdentity(t *testing.T) {
	s := newT3Server(t)
	for _, p := range []string{"/api/info", "/api/context", "/api/diagnostics", "/api", "/api/nope"} {
		rec := serveT3(s, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", p, rec.Code)
		}
		env := decodeT3(t, rec)
		if env.OK || env.Error == nil || env.Error.Code != string(apperr.CodeAuthRequired) {
			t.Fatalf("%s envelope = %+v", p, env)
		}
	}
}

func TestT3ValidHeadersPass(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["name"] != "easyzip" || data["version"] != "test" {
		t.Fatalf("data = %+v", data)
	}
	if _, err := os.Stat(filepath.Join(s.DataDir, "users", "1000")); err != nil {
		t.Fatalf("user dir: %v", err)
	}
}

func TestT3DuplicateHeaderBadRequest(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	req.Header.Add(identity.HeaderUID, "1000")
	req.Header.Add(identity.HeaderUID, "1001")
	req.Header.Set(identity.HeaderUsername, "alice")
	req.Header.Set(identity.HeaderIsAdmin, "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	env := decodeT3(t, rec)
	if env.Error == nil || env.Error.Code != string(apperr.CodeInvalidRequest) {
		t.Fatalf("error = %+v, want INVALID_REQUEST", env.Error)
	}
}

func TestT3PartialHeadersUnauthorized(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	req.Header.Set(identity.HeaderUID, "1000")
	rec := serveT3(s, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestT3InvalidUIDUnauthorized(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	setGatewayHeaders(req, "alice", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestT3AdminInvalidFallsBackFalse(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	setGatewayHeaders(req, "1000", "alice", "yes")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool
		Data struct {
			UID     int
			IsAdmin bool
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.UID != 1000 || out.Data.IsAdmin {
		t.Fatalf("data = %+v", out.Data)
	}
}

func TestT3TCPForgedHeadersIgnored(t *testing.T) {
	s := newT3Server(t)
	s.TrustGatewayHeaders = false
	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	setGatewayHeaders(req, "1000", "alice", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestT3DevIdentityOverridesHeaders(t *testing.T) {
	s := newT3Server(t)
	s.TrustGatewayHeaders = false
	s.DevIdentity = &identity.Identity{UID: 2000, Username: "dev", IsAdmin: true}
	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	setGatewayHeaders(req, "999", "forged", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data struct {
			UID      int
			Username string
			IsAdmin  bool
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.UID != 2000 || out.Data.Username != "dev" || !out.Data.IsAdmin {
		t.Fatalf("data = %+v", out.Data)
	}
}

func TestT3GatewayPrefix(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/app/easyzip/api/context", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	health := serveT3(s, httptest.NewRequest(http.MethodGet, "/app/easyzip/healthz", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d", health.Code)
	}
}

func TestT3Context(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool
		Data struct {
			UID               int
			Username          string
			IsAdmin           bool
			AccessibleFolders []string
			Version           struct{ App, OS string }
			Warning           string
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.UID != 1000 || out.Data.Username != "alice" {
		t.Fatalf("response = %+v", out)
	}
	if out.Data.AccessibleFolders == nil {
		t.Fatalf("accessibleFolders must be an array, got nil")
	}
	if out.Data.Warning == "" {
		t.Fatalf("expected platform warning when platform is not configured")
	}
}

func TestT3UserDirPermissions(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	if rec := serveT3(s, req); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	p := filepath.Join(s.DataDir, "users", "1000")
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsDir() {
		t.Fatalf("%s is not a directory", p)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %o, want 700", st.Mode().Perm())
	}
}

type diagResponse struct {
	OK   bool
	Data struct {
		UID             int
		AuthorizedRoots []string
		LogTail         string
		UptimeSeconds   int64
	}
}

func TestT3DiagnosticsAdmin(t *testing.T) {
	s := newT3Server(t)
	logDir := filepath.Join(s.DataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "app.log"), []byte("line-1\nline-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.StartedAt = time.Now().Add(-2 * time.Second)
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	setGatewayHeaders(req, "1000", "alice", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "easyzip-diagnostics.json") {
		t.Fatalf("content-disposition = %q", cd)
	}
	var out diagResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.AuthorizedRoots) != 1 {
		t.Fatalf("authorizedRoots = %v", out.Data.AuthorizedRoots)
	}
	if !strings.Contains(out.Data.LogTail, "line-2") {
		t.Fatalf("logTail = %q", out.Data.LogTail)
	}
	if out.Data.UptimeSeconds < 1 {
		t.Fatalf("uptime = %d", out.Data.UptimeSeconds)
	}
}

func TestT3DiagnosticsNonAdminHidesRoots(t *testing.T) {
	s := newT3Server(t)
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out diagResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.AuthorizedRoots) != 0 {
		t.Fatalf("authorizedRoots leaked: %v", out.Data.AuthorizedRoots)
	}
}

func TestT3StaticAndSPAFallback(t *testing.T) {
	s := newT3Server(t)
	if err := os.WriteFile(filepath.Join(s.WwwDir, "index.html"), []byte("<html>INDEX</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.WwwDir, "app.js"), []byte("console.log(1)"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.WwwDir, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.WwwDir, "assets", "index-abc.js"), []byte("console.log(2)"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(filepath.Dir(s.WwwDir), "secret.txt")
	if err := os.WriteFile(secret, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := serveT3(s, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("app.js status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("app.js Cache-Control = %q", got)
	}
	rec = serveT3(s, httptest.NewRequest(http.MethodGet, "/assets/index-abc.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("asset status=%d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("asset Cache-Control = %q", got)
	}
	rec = serveT3(s, httptest.NewRequest(http.MethodGet, "/deep/route", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "INDEX") {
		t.Fatalf("spa status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("spa Cache-Control = %q", got)
	}
	for _, p := range []string{"/../secret.txt", "/..\\secret.txt"} {
		rec = serveT3(s, httptest.NewRequest(http.MethodGet, p, nil))
		if strings.Contains(rec.Body.String(), "SECRET") {
			t.Fatalf("%s leaked outside WwwDir", p)
		}
	}
}

func TestT3UnknownAPINotSPA(t *testing.T) {
	s := newT3Server(t)
	if err := os.WriteFile(filepath.Join(s.WwwDir, "index.html"), []byte("<html>INDEX</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/nope", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "INDEX") {
		t.Fatalf("unknown API fell back to SPA index")
	}
}

func TestT3LimitBody(t *testing.T) {
	h := limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name string
		path string
		size int
		want int
	}{
		{"api over 1MB", "/api/upload", maxAPIBody + 1, http.StatusRequestEntityTooLarge},
		{"api under 1MB", "/api/upload", maxAPIBody - 1, http.StatusOK},
		{"static ignores API limit", "/static", maxAPIBody + 1, http.StatusOK},
		{"vault import allows 1MB+", "/api/vault/import", maxAPIBody + 1, http.StatusOK},
		{"vault import over 12MB", "/api/vault/import", maxVaultImportBody + 1, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(strings.Repeat("x", tc.size)))
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}

func TestT3StatusForCode(t *testing.T) {
	cases := map[apperr.Code]int{
		apperr.CodeInvalidRequest:    http.StatusBadRequest,
		apperr.CodeAuthRequired:      http.StatusUnauthorized,
		apperr.CodePasswordRequired:  http.StatusUnauthorized,
		apperr.CodePasswordWrong:     http.StatusUnauthorized,
		apperr.CodePathNotAuthorized: http.StatusForbidden,
		apperr.CodeACLDenied:         http.StatusForbidden,
		apperr.CodeDestNotWritable:   http.StatusForbidden,
		apperr.CodePathNotFound:      http.StatusNotFound,
		apperr.CodeJobNotFound:       http.StatusNotFound,
		apperr.CodeUnsupportedFormat: http.StatusUnsupportedMediaType,
		apperr.CodeDiskFull:          http.StatusInsufficientStorage,
		apperr.CodeJobCancelled:      http.StatusConflict,
		apperr.CodePathIsVolumeTail:  http.StatusConflict,
		apperr.CodeExpansionLimit:    http.StatusRequestEntityTooLarge,
		apperr.CodeArchiveCorrupt:    http.StatusUnprocessableEntity,
		apperr.CodeMissingVolume:     http.StatusUnprocessableEntity,
		apperr.CodeDestNotEmpty:      http.StatusUnprocessableEntity,
		apperr.CodeEngineMissing:     http.StatusInternalServerError,
	}
	for code, want := range cases {
		if got := StatusForCode(code); got != want {
			t.Fatalf("%s = %d, want %d", code, got, want)
		}
	}
}

func TestT3FailApp(t *testing.T) {
	rec := httptest.NewRecorder()
	FailApp(rec, apperr.New(apperr.CodeACLDenied, "没有权限", "请选择其他目录"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rec.Code)
	}
	env := decodeT3(t, rec)
	if env.OK || env.Error == nil || env.Error.Code != string(apperr.CodeACLDenied) {
		t.Fatalf("envelope = %+v", env)
	}

	rec = httptest.NewRecorder()
	FailApp(rec, errors.New("boom"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
}

type fakeACL struct {
	allow    bool
	err      error
	gotUID   int
	gotPaths []string
}

func (f *fakeACL) CheckUserACL(_ context.Context, uid int, paths []string) ([]platform.ACL, error) {
	f.gotUID = uid
	f.gotPaths = append([]string(nil), paths...)
	if f.err != nil {
		return nil, f.err
	}
	out := make([]platform.ACL, len(paths))
	for i, p := range paths {
		out[i] = platform.ACL{Path: p, Readable: f.allow, Writable: f.allow, Deletable: f.allow}
	}
	return out, nil
}

func TestT3FSListAuthorized(t *testing.T) {
	s := newT3Server(t)
	root := s.Guard.Roots()[0]
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeACL{allow: true}
	s.Access = authz.New(s.Guard, fake)

	req := httptest.NewRequest(http.MethodGet, "/api/fs/list?path="+url.QueryEscape(root), nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool
		Data struct {
			Path    string
			Entries []struct {
				Name  string
				IsDir bool
				Size  int64
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.Path != root {
		t.Fatalf("data = %+v", out.Data)
	}
	if len(out.Data.Entries) != 1 || out.Data.Entries[0].Name != "a.txt" || out.Data.Entries[0].Size != 5 {
		t.Fatalf("entries = %+v", out.Data.Entries)
	}
	if fake.gotUID != 1000 || len(fake.gotPaths) != 1 || fake.gotPaths[0] != root {
		t.Fatalf("checker call uid=%d paths=%v", fake.gotUID, fake.gotPaths)
	}
}

func TestT3FSListACLDenied(t *testing.T) {
	s := newT3Server(t)
	root := s.Guard.Roots()[0]
	s.Access = authz.New(s.Guard, &fakeACL{allow: false})
	req := httptest.NewRequest(http.MethodGet, "/api/fs/list?path="+url.QueryEscape(root), nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	if env.Error == nil || env.Error.Code != string(apperr.CodeACLDenied) {
		t.Fatalf("envelope = %+v", env)
	}
}

func TestT3FSListACLErrorFallsBackToFS(t *testing.T) {
	s := newT3Server(t)
	root := s.Guard.Roots()[0]
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Access = authz.New(s.Guard, &fakeACL{err: errors.New("platform down")})
	req := httptest.NewRequest(http.MethodGet, "/api/fs/list?path="+url.QueryEscape(root), nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestT3FSListRejectsOutsideRoot(t *testing.T) {
	s := newT3Server(t)
	outside := t.TempDir()
	fake := &fakeACL{allow: true}
	s.Access = authz.New(s.Guard, fake)
	req := httptest.NewRequest(http.MethodGet, "/api/fs/list?path="+url.QueryEscape(outside), nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if fake.gotPaths != nil {
		t.Fatalf("checker must not be called for a path outside roots: %v", fake.gotPaths)
	}
}

func TestT3FSListMissingPath(t *testing.T) {
	s := newT3Server(t)
	s.Access = authz.New(s.Guard, &fakeACL{allow: true})
	req := httptest.NewRequest(http.MethodGet, "/api/fs/list", nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}
