package job

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzip/internal/extract"
	"easyzip/internal/fingerprint"
	"easyzip/internal/store"
)

func encodingPtr(s string) *string { return &s }

func TestExtractUsesConfiguredEncoding(t *testing.T) {
	first := "/x/a.7z"
	seen := make(chan string, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Encoding
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{Encoding: encodingPtr("gbk")},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		// gbk 归一为 gb18030 后再交给解压层。
		if got != "gb18030" {
			t.Fatalf("encoding = %q, want gb18030", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}
}

func TestRememberedEncodingAppliedAndExplicitSaved(t *testing.T) {
	dataDir := t.TempDir()
	base := t.TempDir()
	first := filepath.Join(t.TempDir(), "a.7z")
	if err := os.WriteFile(first, []byte("archive-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := fingerprint.ContentFingerprint(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEncoding("1000", fp, "big5"); err != nil {
		t.Fatal(err)
	}

	seen := make(chan string, 2)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Encoding
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := NewManager(st, allowChecker{base: base}, svc, 1)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: first}},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		if got != "big5" {
			t.Fatalf("remembered encoding = %q, want big5", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}

	second := filepath.Join(t.TempDir(), "b.7z")
	if err := os.WriteFile(second, []byte("archive-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.groups[second] = testGroup(second)
	svc.mu.Unlock()
	res, err = m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: second}},
		Defaults: Defaults{Encoding: encodingPtr("cp932")},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		if got != "cp932" {
			t.Fatalf("explicit encoding = %q, want cp932", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}

	fp2, err := fingerprint.ContentFingerprint(second)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := st.LoadArchiveMeta("1000")
	if err != nil {
		t.Fatal(err)
	}
	if enc, ok := meta.LookupEncoding(fp2); !ok || enc != "cp932" {
		t.Fatalf("explicit choice not remembered: %q,%v", enc, ok)
	}
}
