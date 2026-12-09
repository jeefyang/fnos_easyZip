package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"easyzip/internal/engine"
)

func TestRecoverLandingSingleRoot(t *testing.T) {
	base := t.TempDir()
	temp := filepath.Join(base, ".easyzip-tmp-job1")
	writeFiles(t, temp, map[string]string{"X/a.txt": "a"})

	var got string
	target, _, err := RecoverLanding(base, "job1", "pkg", true, func(t string, _, _ uint64, _ bool) { got = t })
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "X")
	if target != want || got != want {
		t.Fatalf("target = %s, callback = %s, want %s", target, got, want)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustNotExist(t, temp)
}

func TestRecoverLandingNoTemp(t *testing.T) {
	base := t.TempDir()
	_, _, err := RecoverLanding(base, "job1", "pkg", true, nil)
	if !errors.Is(err, ErrNoTemp) {
		t.Fatalf("err = %v, want ErrNoTemp", err)
	}
}

func TestRecoverLandingEmptyTemp(t *testing.T) {
	base := t.TempDir()
	temp := filepath.Join(base, ".easyzip-tmp-job1")
	if err := os.Mkdir(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err := RecoverLanding(base, "job1", "pkg", true, nil)
	if !errors.Is(err, ErrEmptyTemp) {
		t.Fatalf("err = %v, want ErrEmptyTemp", err)
	}
}

func TestRecoverLandingRejectsSymlinkTemp(t *testing.T) {
	base := t.TempDir()
	other := t.TempDir()
	writeFiles(t, other, map[string]string{"keep.txt": "keep"})
	if err := os.Symlink(other, filepath.Join(base, ".easyzip-tmp-job1")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, _, err := RecoverLanding(base, "job1", "pkg", true, nil); err == nil {
		t.Fatal("symlinked temp dir must be rejected")
	}
	mustExist(t, filepath.Join(other, "keep.txt"))
}

func TestTempDirRejectsUnsafeInput(t *testing.T) {
	base := t.TempDir()
	for _, id := range []string{"", "../escape", "a/b", "a\\b", "a b"} {
		if _, err := TempDir(base, id); err == nil {
			t.Fatalf("TempDir accepted %q", id)
		}
	}
	if _, err := TempDir("relative", "job1"); err == nil {
		t.Fatal("TempDir accepted relative base")
	}
}

func TestTempSizeCountsRegularFiles(t *testing.T) {
	base := t.TempDir()
	temp := filepath.Join(base, ".easyzip-tmp-job1")
	writeFiles(t, temp, map[string]string{"a.txt": "12345", "X/b.txt": "123"})
	if got := TempSize(base, "job1"); got != 8 {
		t.Fatalf("TempSize = %d, want 8", got)
	}
	if got := TempSize(base, "missing"); got != 0 {
		t.Fatalf("missing TempSize = %d, want 0", got)
	}
	if got := TempSize("relative", "job1"); got != 0 {
		t.Fatalf("invalid base TempSize = %d, want 0", got)
	}
}

func TestDeleteSourcesStopsOnCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.7z.001")
	writeFiles(t, dir, map[string]string{"a.7z.001": "x"})
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	deleted, _, err := deleteSources(ctx, []Snapshot{snapshotOf(path, fi)}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted = %v", deleted)
	}
	mustExist(t, path)
}

func TestExtractReportsTargetBeforeLanded(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	var target string
	var phases []Phase
	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
		OnTarget: func(t string, _, _ uint64, _ bool) { target = t },
		OnPhase:  func(p Phase) { phases = append(phases, p) },
	})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "X")
	if target != want || res.Target != want {
		t.Fatalf("target = %s, result = %s, want %s", target, res.Target, want)
	}
	landing, landed := -1, -1
	for i, p := range phases {
		switch p {
		case PhaseLanding:
			landing = i
		case PhaseLanded:
			landed = i
		}
	}
	if landing < 0 || landed < 0 || landing > landed {
		t.Fatalf("phases = %v", phases)
	}
}
