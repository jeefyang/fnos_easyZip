package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeELF 返回一个最小的 x86_64 静态 ELF 头，足以通过 validateELF。
func fakeELF() []byte {
	h := make([]byte, 64)
	copy(h, "\x7fELF")
	h[4] = 2                                  // ELFCLASS64
	h[5] = 1                                  // little endian
	h[6] = 1                                  // EV_CURRENT
	binary.LittleEndian.PutUint16(h[16:], 2)  // ET_EXEC
	binary.LittleEndian.PutUint16(h[18:], 62) // EM_X86_64
	binary.LittleEndian.PutUint32(h[20:], 1)  // EV_CURRENT
	binary.LittleEndian.PutUint16(h[52:], 64) // e_ehsize
	binary.LittleEndian.PutUint16(h[58:], 64) // e_shentsize
	return h
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func buildZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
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

func frontendEntries(t *testing.T, pages map[string]string) (map[string][]byte, string) {
	t.Helper()
	dir := t.TempDir()
	entries := make(map[string][]byte, len(pages))
	for name, body := range pages {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := hashTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range pages {
		entries["www/"+name] = []byte(body)
	}
	return entries, sum
}

func updateZip(t *testing.T, version string, frontend bool) []byte {
	t.Helper()
	bin := fakeELF()
	entries := map[string][]byte{
		"easyzip": bin,
	}
	frontSHA := ""
	if frontend {
		wwwEntries, sum := frontendEntries(t, map[string]string{"index.html": "<html>v" + version + "</html>"})
		for name, data := range wwwEntries {
			entries[name] = data
		}
		frontSHA = sum
	}
	manifest := Manifest{Version: version, BackendSHA256: shaHex(bin), FrontendSHA256: frontSHA}
	mb, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	entries["manifest.json"] = mb
	return buildZip(t, entries)
}

func builtinBinaryFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "easyzip")
	if err := os.WriteFile(p, fakeELF(), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInstallZipActivatesVersionAndFrontend(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	res, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", true)), "easyzip.zip", "")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.Version != "0.2.0" || !res.Frontend || res.Previous != "" {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(data, "versions", "0.2.0", "easyzip")); err != nil {
		t.Fatalf("version binary: %v", err)
	}
	if cur := readVersionFile(filepath.Join(data, "current")); cur != "0.2.0" {
		t.Fatalf("current = %q", cur)
	}
	if _, err := os.Stat(filepath.Join(data, "www", "index.html")); err != nil {
		t.Fatalf("frontend: %v", err)
	}
	st := svc.Status()
	if st.Current != "0.2.0" || !svc.CanRollback() {
		t.Fatalf("status = %+v", st)
	}
}

func TestSecondInstallKeepsPreviousAndRollback(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", true)), "a.zip", ""); err != nil {
		t.Fatalf("install v2: %v", err)
	}
	res, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.3.0", true)), "b.zip", "")
	if err != nil {
		t.Fatalf("install v3: %v", err)
	}
	if res.Previous != "0.2.0" {
		t.Fatalf("previous = %q", res.Previous)
	}
	if _, err := os.Stat(filepath.Join(data, "versions", "0.2.0", "easyzip")); err != nil {
		t.Fatalf("previous version pruned: %v", err)
	}
	rb, err := svc.Rollback()
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rb.Version != "0.2.0" || rb.Binary != filepath.Join(data, "versions", "0.2.0", "easyzip") {
		t.Fatalf("rollback = %+v", rb)
	}
	if st := svc.Status(); st.Current != "0.2.0" || !st.RolledBack || st.RollbackFrom != "0.3.0" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(data, "previous")); !os.IsNotExist(err) {
		t.Fatalf("previous pointer still exists: %v", err)
	}
}

func TestRollbackAfterBinaryOnlyKeepsFrontend(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", true)), "a.zip", ""); err != nil {
		t.Fatalf("install v2: %v", err)
	}
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.3.0", false)), "b.zip", ""); err != nil {
		t.Fatalf("install v3: %v", err)
	}
	if _, err := svc.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(data, "www", "index.html"))
	if err != nil {
		t.Fatalf("hot frontend should stay: %v", err)
	}
	if !strings.Contains(string(page), "v0.2.0") {
		t.Fatalf("frontend = %q, want v0.2.0 page", page)
	}
}

func TestRollbackToBuiltinRemovesPointer(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", true)), "a.zip", ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	rb, err := svc.Rollback()
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rb.Version != "0.1.0" || rb.Binary != svc.BuiltinBinary {
		t.Fatalf("rollback = %+v", rb)
	}
	if _, err := os.Stat(filepath.Join(data, "current")); !os.IsNotExist(err) {
		t.Fatalf("current pointer should be gone: %v", err)
	}
	if svc.CanRollback() {
		t.Fatal("canRollback should be false")
	}
	if _, err := os.Stat(filepath.Join(data, "www")); !os.IsNotExist(err) {
		t.Fatalf("hot frontend should be removed: %v", err)
	}
}

func TestInstallRejectsManifestSHAMismatch(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", "", "")
	bin := fakeELF()
	manifest, _ := json.Marshal(Manifest{Version: "0.2.0", BackendSHA256: shaHex([]byte("other"))})
	payload := buildZip(t, map[string][]byte{"manifest.json": manifest, "easyzip": bin})
	_, err := svc.Install(context.Background(), bytes.NewReader(payload), "bad.zip", "")
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRejectsMissingFrontendSHA(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", "", "")
	bin := fakeELF()
	manifest, _ := json.Marshal(Manifest{Version: "0.2.0", BackendSHA256: shaHex(bin)})
	payload := buildZip(t, map[string][]byte{
		"manifest.json":  manifest,
		"easyzip":        bin,
		"www/index.html": []byte("<html></html>"),
	})
	_, err := svc.Install(context.Background(), bytes.NewReader(payload), "bad.zip", "")
	if err == nil || !strings.Contains(err.Error(), "frontendSha256") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRejectsZipSlip(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", "", "")
	bin := fakeELF()
	manifest, _ := json.Marshal(Manifest{Version: "0.2.0", BackendSHA256: shaHex(bin)})
	payload := buildZip(t, map[string][]byte{
		"manifest.json": manifest,
		"easyzip":       bin,
		"../evil.txt":   []byte("x"),
	})
	_, err := svc.Install(context.Background(), bytes.NewReader(payload), "bad.zip", "")
	if err == nil || !strings.Contains(err.Error(), "非法路径") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRejectsNonELF(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", "", "")
	bin := []byte("#!/bin/sh\necho hi\n")
	manifest, _ := json.Marshal(Manifest{Version: "0.2.0", BackendSHA256: shaHex(bin)})
	payload := buildZip(t, map[string][]byte{"manifest.json": manifest, "easyzip": bin})
	_, err := svc.Install(context.Background(), bytes.NewReader(payload), "bad.zip", "")
	if err == nil || !strings.Contains(err.Error(), "ELF") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRejectsSameVersionAndBadName(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", false)), "a.zip", ""); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "0.2.0", false)), "b.zip", ""); err == nil {
		t.Fatal("same version should be rejected")
	}
	if _, err := svc.Install(context.Background(), bytes.NewReader(updateZip(t, "../evil", false)), "c.zip", ""); err == nil {
		t.Fatal("bad version should be rejected")
	}
}

func TestInstallVerifiesOptionalSHA(t *testing.T) {
	data := t.TempDir()
	svc := New(data, "0.1.0", builtinBinaryFile(t), "")
	payload := updateZip(t, "0.2.0", false)
	if _, err := svc.Install(context.Background(), bytes.NewReader(payload), "a.zip", shaHex(payload)); err != nil {
		t.Fatalf("install with sha: %v", err)
	}
	payload2 := updateZip(t, "0.3.0", false)
	if _, err := svc.Install(context.Background(), bytes.NewReader(payload2), "b.zip", strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong sha should be rejected")
	}
}

func TestStatusEmpty(t *testing.T) {
	svc := New(t.TempDir(), "0.1.0", "", "")
	st := svc.Status()
	if st.Current != "0.1.0" || st.Builtin != "0.1.0" || st.RolledBack || svc.CanRollback() {
		t.Fatalf("status = %+v", st)
	}
}
