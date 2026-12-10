package httpapi

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzip/internal/job"
	"easyzip/internal/updater"
)

func updateTestServer(t *testing.T, builtin string) (*Server, <-chan string) {
	t.Helper()
	s := newT3Server(t)
	s.Updater = updater.New(s.DataDir, "0.1.0", builtin, "")
	s.Jobs = job.NewManager(nil, nil, nil, 2)
	ch := make(chan string, 4)
	s.RequestRestart = func(bin string) { ch <- bin }
	return s, ch
}

func testELF() []byte {
	h := make([]byte, 64)
	copy(h, "\x7fELF")
	h[4] = 2
	h[5] = 1
	h[6] = 1
	binary.LittleEndian.PutUint16(h[16:], 2)
	binary.LittleEndian.PutUint16(h[18:], 62)
	binary.LittleEndian.PutUint32(h[20:], 1)
	binary.LittleEndian.PutUint16(h[52:], 64)
	binary.LittleEndian.PutUint16(h[58:], 64)
	return h
}

func testUpdateZip(t *testing.T, version string) []byte {
	t.Helper()
	bin := testELF()
	sum := sha256.Sum256(bin)
	manifest, err := json.Marshal(updater.Manifest{
		Version:       version,
		BackendSHA256: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"manifest.json": manifest, "easyzip": bin} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func updateMultipart(t *testing.T, payload []byte, sha string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "easyzip.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if sha != "" {
		if err := mw.WriteField("sha256", sha); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func waitRestart(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case bin := <-ch:
		return bin
	case <-time.After(3 * time.Second):
		t.Fatal("restart was not triggered")
		return ""
	}
}

func TestUpdateRequiresAdmin(t *testing.T) {
	s, _ := updateTestServer(t, "")
	payload := testUpdateZip(t, "0.2.0")
	body, ct := updateMultipart(t, payload, "")
	req := httptest.NewRequest(http.MethodPost, "/api/admin/update", body)
	req.Header.Set("Content-Type", ct)
	setGatewayHeaders(req, "1000", "alice", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	if env.Error == nil || env.Error.Code != "ACL_DENIED" {
		t.Fatalf("error = %+v", env.Error)
	}
}

func TestUpdateStatusReported(t *testing.T) {
	s, _ := updateTestServer(t, "")
	req := httptest.NewRequest(http.MethodGet, "/api/admin/update", nil)
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["current"] != "0.1.0" || data["canRollback"] != false {
		t.Fatalf("data = %+v", data)
	}
}

func TestUpdateUploadInstallsAndRestarts(t *testing.T) {
	builtin := filepath.Join(t.TempDir(), "easyzip")
	if err := os.WriteFile(builtin, testELF(), 0o755); err != nil {
		t.Fatal(err)
	}
	s, restarts := updateTestServer(t, builtin)
	payload := testUpdateZip(t, "0.2.0")
	sum := sha256.Sum256(payload)
	body, ct := updateMultipart(t, payload, hex.EncodeToString(sum[:]))
	req := httptest.NewRequest(http.MethodPost, "/api/admin/update", body)
	req.Header.Set("Content-Type", ct)
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["version"] != "0.2.0" || data["restarting"] != true {
		t.Fatalf("data = %+v", data)
	}
	bin := waitRestart(t, restarts)
	want := filepath.Join(s.DataDir, "versions", "0.2.0", "easyzip")
	if bin != want {
		t.Fatalf("restart binary = %q, want %q", bin, want)
	}
	if _, err := os.Stat(filepath.Join(s.DataDir, "current")); err != nil {
		t.Fatalf("current pointer: %v", err)
	}
}

func TestUpdateUploadRejectsSHA(t *testing.T) {
	s, _ := updateTestServer(t, "")
	body, ct := updateMultipart(t, testUpdateZip(t, "0.2.0"), "not-a-sha")
	req := httptest.NewRequest(http.MethodPost, "/api/admin/update", body)
	req.Header.Set("Content-Type", ct)
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRollbackWithoutUpdateConflicts(t *testing.T) {
	s, _ := updateTestServer(t, "")
	req := httptest.NewRequest(http.MethodPost, "/api/admin/rollback", bytes.NewReader([]byte("{}")))
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRollbackAfterUpdateRestarts(t *testing.T) {
	builtin := filepath.Join(t.TempDir(), "easyzip")
	if err := os.WriteFile(builtin, testELF(), 0o755); err != nil {
		t.Fatal(err)
	}
	s, restarts := updateTestServer(t, builtin)
	body, ct := updateMultipart(t, testUpdateZip(t, "0.2.0"), "")
	req := httptest.NewRequest(http.MethodPost, "/api/admin/update", body)
	req.Header.Set("Content-Type", ct)
	setGatewayHeaders(req, "1000", "admin", "true")
	if rec := serveT3(s, req); rec.Code != http.StatusOK {
		t.Fatalf("update status = %d body=%s", rec.Code, rec.Body.String())
	}
	waitRestart(t, restarts)

	req = httptest.NewRequest(http.MethodPost, "/api/admin/rollback", bytes.NewReader([]byte("{}")))
	setGatewayHeaders(req, "1000", "admin", "true")
	rec := serveT3(s, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback status = %d body=%s", rec.Code, rec.Body.String())
	}
	if bin := waitRestart(t, restarts); bin != builtin {
		t.Fatalf("restart binary = %q, want %q", bin, builtin)
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["version"] != "0.1.0" {
		t.Fatalf("data = %+v", data)
	}
}
