package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"easyzip/internal/apperr"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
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

func TestNativeCompressStreams(t *testing.T) {
	for _, format := range []string{"zst", "lz4", "br"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "note.txt")
			if err := os.WriteFile(src, []byte("hello native"), 0o600); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(dir, "out."+format)
			var last float64 = -1
			err := (&nativeEngine{}).Compress(context.Background(), CompressRequest{
				Sources: []string{src}, Dest: dest, Format: format, Level: 5,
			}, func(p Progress) {
				if p.Percent < last {
					t.Fatalf("progress went backwards: %v -> %v", last, p.Percent)
				}
				last = p.Percent
			})
			if err != nil {
				t.Fatalf("compress: %v", err)
			}
			if last != 100 {
				t.Fatalf("final progress = %v, want 100", last)
			}
			f, err := os.Open(dest)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var r io.Reader
			switch format {
			case "zst":
				zr, err := zstd.NewReader(f)
				if err != nil {
					t.Fatal(err)
				}
				defer zr.Close()
				r = zr
			case "lz4":
				r = lz4.NewReader(f)
			case "br":
				r = brotli.NewReader(f)
			}
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("decompress: %v", err)
			}
			if string(b) != "hello native" {
				t.Fatalf("content = %q", b)
			}
		})
	}
}

func TestNativeCompressTarStreams(t *testing.T) {
	for _, format := range []string{"tar.lz4", "tar.br"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			sub := filepath.Join(dir, "资料")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "说明.txt"), []byte("说明内容"), 0o600); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(dir, "out."+format)
			if err := (&nativeEngine{}).Compress(context.Background(), CompressRequest{
				Sources: []string{sub}, Dest: dest, Format: format, Level: 5,
			}, nil); err != nil {
				t.Fatalf("compress: %v", err)
			}
			f, err := os.Open(dest)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var r io.Reader
			if format == "tar.lz4" {
				r = lz4.NewReader(f)
			} else {
				r = brotli.NewReader(f)
			}
			tr := tar.NewReader(r)
			found := false
			for {
				hdr, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("tar read: %v", err)
				}
				if hdr.Name == "资料/说明.txt" {
					b, _ := io.ReadAll(tr)
					if string(b) != "说明内容" {
						t.Fatalf("content = %q", b)
					}
					found = true
				}
			}
			if !found {
				t.Fatal("tar entry not found")
			}
		})
	}
}

func TestNativeCompressStreamRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	err := (&nativeEngine{}).Compress(context.Background(), CompressRequest{
		Sources: []string{dir}, Dest: filepath.Join(dir, "out.zst"), Format: "zst",
	}, nil)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidRequest {
		t.Fatalf("err = %v, want INVALID_REQUEST", err)
	}
}

func TestNativeCompressRoundTripExtract(t *testing.T) {
	n := &nativeEngine{}
	for _, format := range []string{"zst", "lz4", "br"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "a.bin")
			if err := os.WriteFile(src, []byte("roundtrip"), 0o600); err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(dir, "a.bin."+format)
			if err := n.Compress(context.Background(), CompressRequest{
				Sources: []string{src}, Dest: archive, Format: format,
			}, nil); err != nil {
				t.Fatal(err)
			}
			if err := n.Test(context.Background(), TestRequest{Archive: archive}); err != nil {
				t.Fatalf("test: %v", err)
			}
			out := t.TempDir()
			if err := n.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: out}, nil); err != nil {
				t.Fatalf("extract: %v", err)
			}
			b, err := os.ReadFile(filepath.Join(out, "a.bin"))
			if err != nil || string(b) != "roundtrip" {
				t.Fatalf("content = %q err=%v", b, err)
			}
		})
	}
}

func TestNativeTarCompressRoundTripExtract(t *testing.T) {
	n := &nativeEngine{}
	for _, format := range []string{"tar.lz4", "tar.br"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			sub := filepath.Join(dir, "资料")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "说明.txt"), []byte("内容"), 0o600); err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(dir, "out."+format)
			if err := n.Compress(context.Background(), CompressRequest{
				Sources: []string{sub}, Dest: archive, Format: format,
			}, nil); err != nil {
				t.Fatal(err)
			}
			if err := n.Test(context.Background(), TestRequest{Archive: archive}); err != nil {
				t.Fatalf("test: %v", err)
			}
			out := t.TempDir()
			if err := n.Extract(context.Background(), ExtractRequest{Archive: archive, Dest: out}, nil); err != nil {
				t.Fatalf("extract: %v", err)
			}
			b, err := os.ReadFile(filepath.Join(out, "资料", "说明.txt"))
			if err != nil || string(b) != "内容" {
				t.Fatalf("content = %q err=%v", b, err)
			}
		})
	}
}

func TestManagerTestWithFormatForPartFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.bin")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "out.tar.br")
	if err := (&nativeEngine{}).Compress(context.Background(), CompressRequest{
		Sources: []string{src}, Dest: archive, Format: "tar.br",
	}, nil); err != nil {
		t.Fatal(err)
	}
	part := archive + ".easyzip-part"
	if err := os.Rename(archive, part); err != nil {
		t.Fatal(err)
	}
	m := NewManager(Paths{}, 0)
	if err := m.Test(context.Background(), TestRequest{Archive: part, Format: "tar.br"}); err != nil {
		t.Fatalf("test part: %v", err)
	}
}
