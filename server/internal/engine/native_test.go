package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/pierrec/lz4/v4"
)

func TestNativeLz4(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "笔记.txt.lz4")
	var buf bytes.Buffer
	w := lz4.NewWriter(&buf)
	if _, err := w.Write([]byte("hello lz4")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	n := &nativeEngine{}
	res, err := n.List(context.Background(), ListRequest{Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "笔记.txt" {
		t.Fatalf("list: %+v", res.Entries)
	}
	out := t.TempDir()
	if err := n.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: out}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "笔记.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello lz4" {
		t.Fatalf("content: %q", b)
	}
}

func TestNativeBrotli(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "data.bin.br")
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	if _, err := w.Write([]byte("hello br")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	n := &nativeEngine{}
	if err := n.Test(context.Background(), TestRequest{Archive: archive}); err != nil {
		t.Fatal(err)
	}
	if err := n.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: out}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "data.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello br" {
		t.Fatalf("content: %q", b)
	}
}
