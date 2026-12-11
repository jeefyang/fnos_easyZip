package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"github.com/andybalholm/brotli"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/openpgp"
	"golang.org/x/crypto/openpgp/armor"
	"golang.org/x/crypto/openpgp/packet"

	"easyzip/internal/apperr"
)

func encryptGPG(t *testing.T, path, password string, plain []byte, armored bool) {
	t.Helper()
	var buf bytes.Buffer
	w, err := openpgp.SymmetricallyEncrypt(&buf, []byte(password), nil, &packet.Config{S2KCount: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data := append([]byte(nil), buf.Bytes()...)
	if armored {
		buf.Reset()
		aw, err := armor.Encode(&buf, "PGP MESSAGE", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := aw.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := aw.Close(); err != nil {
			t.Fatal(err)
		}
		data = buf.Bytes()
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGPGListAndExtractSingleFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	archive := filepath.Join(dir, "secret.txt.gpg")
	encryptGPG(t, archive, "s3cret", []byte("hello gpg"), false)
	m := NewManager(Paths{}, time.Minute)

	if _, err := m.List(context.Background(), ListRequest{Archive: archive}); codeOf(err) != apperr.CodePasswordRequired {
		t.Fatalf("list without password = %v, want PASSWORD_REQUIRED", err)
	}
	if _, err := m.List(context.Background(), ListRequest{Archive: archive, Password: "bad"}); codeOf(err) != apperr.CodePasswordWrong {
		t.Fatalf("list with wrong password = %v, want PASSWORD_WRONG", err)
	}
	res, err := m.List(context.Background(), ListRequest{Archive: archive, Password: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "secret.txt" {
		t.Fatalf("entries = %+v", res.Entries)
	}

	dest := filepath.Join(dir, "out")
	if err := m.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: dest, Password: "s3cret"}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "secret.txt"))
	if err != nil || string(got) != "hello gpg" {
		t.Fatalf("content = %q, err=%v", got, err)
	}
}

func TestGPGArmoredAndNestedTarBr(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	var tarBuf bytes.Buffer
	gz := brotli.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	body := []byte("nested hello")
	if err := tw.WriteHeader(&tar.Header{Name: "inside.txt", Mode: 0o600, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(dir, "backup.tar.br.asc")
	encryptGPG(t, archive, "pw", tarBuf.Bytes(), true)
	m := NewManager(Paths{}, time.Minute)

	res, err := m.List(context.Background(), ListRequest{Archive: archive, Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "inside.txt" {
		t.Fatalf("entries = %+v", res.Entries)
	}

	dest := filepath.Join(dir, "out")
	if err := m.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: dest, Password: "pw"}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "inside.txt"))
	if err != nil || string(got) != "nested hello" {
		t.Fatalf("content = %q, err=%v", got, err)
	}
}
