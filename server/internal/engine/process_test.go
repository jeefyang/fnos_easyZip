package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func readArgv(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read argv: %v", err)
	}
	var args []string
	if err := json.Unmarshal(b, &args); err != nil {
		t.Fatalf("decode argv: %v", err)
	}
	return args
}

func TestPasswordOnlyViaStdin(t *testing.T) {
	m, rec, stdinPath := newShimManager(t, "7zz", "record", 5*time.Second)
	const password = "s3cret-密码"
	if err := m.Test(context.Background(), TestRequest{
		Archive:  "/data/a.7z",
		Password: password,
		Entries:  []string{"a.txt"},
	}); err != nil {
		t.Fatal(err)
	}
	args := readArgv(t, rec)
	for _, a := range args {
		if strings.Contains(a, password) {
			t.Fatalf("password leaked into argv: %q (%v)", a, args)
		}
		if a == "-p" || strings.HasPrefix(a, "-p") {
			t.Fatalf("decompress must not carry -p, password goes via prompt+stdin only: %v", args)
		}
	}
	b, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if string(b) != password+"\n" {
		t.Fatalf("stdin got %q", string(b))
	}
}

func TestEmptyPasswordWritesNoStdin(t *testing.T) {
	m, rec, stdinPath := newShimManager(t, "7zz", "record", 5*time.Second)
	if err := m.Test(context.Background(), TestRequest{Archive: "/data/a.zip"}); err != nil {
		t.Fatal(err)
	}
	args := readArgv(t, rec)
	if containsArg(args, "-p") {
		t.Fatalf("empty password must not add -p: %v", args)
	}
	b, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if len(b) != 0 {
		t.Fatalf("stdin should be empty, got %q", b)
	}
}

func TestProgressCallback(t *testing.T) {
	m, _, _ := newShimManager(t, "7zz", "progress", 5*time.Second)
	dest := t.TempDir()
	var seen []float64
	err := m.Extract(context.Background(), ExtractRequest{
		Archive: "/data/a.7z",
		Dest:    dest,
	}, func(p Progress) {
		seen = append(seen, p.Percent)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) < 2 || seen[0] != 42 || seen[len(seen)-1] != 100 {
		t.Fatalf("progress not parsed: %v", seen)
	}
}

func TestListViaShim(t *testing.T) {
	m, _, _ := newShimManager(t, "7zz", "slt", 5*time.Second)
	res, err := m.List(context.Background(), ListRequest{Archive: "/data/a.7z"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("entries: %+v", res.Entries)
	}
	if res.Entries[1].Name != "报告.txt" {
		t.Fatalf("name: %q", res.Entries[1].Name)
	}
}

func TestCancel(t *testing.T) {
	m, _, _ := newShimManager(t, "7zz", "sleep", 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	err := m.Extract(ctx, ExtractRequest{Archive: "/data/a.7z", Dest: t.TempDir()}, nil)
	if codeOf(err) != "JOB_CANCELLED" {
		t.Fatalf("want JOB_CANCELLED, got %v", err)
	}
}

func TestTimeout(t *testing.T) {
	m, _, _ := newShimManager(t, "7zz", "sleep", 250*time.Millisecond)
	err := m.Extract(context.Background(), ExtractRequest{Archive: "/data/a.7z", Dest: t.TempDir()}, nil)
	if codeOf(err) != "ENGINE_FAILED" {
		t.Fatalf("want ENGINE_FAILED, got %v", err)
	}
}
