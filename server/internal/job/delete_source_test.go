package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/extract"
)

func doneExtractJob(t *testing.T, svc Extractor) (*Manager, string) {
	t.Helper()
	first := "/x/a.7z.001"
	m := newTestManager(t, svc, allowChecker{}, 1)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{DeleteSource: boolPtr(true)},
	})
	if err != nil || len(res.Jobs) != 1 {
		t.Fatalf("submit = %+v, %v", res, err)
	}
	m.mu.Lock()
	j := m.jobs[res.Jobs[0].ID]
	j.State = StateDone
	ended := time.Now().UTC()
	j.EndedAt = &ended
	m.mu.Unlock()
	return m, j.ID
}

func TestRetryDeleteSourceUpdatesDeletedAndWarnings(t *testing.T) {
	first := "/x/a.7z.001"
	g := testGroup(first, first, "/x/a.7z.002")
	g.Snapshots = []extract.Snapshot{{Path: first}, {Path: "/x/a.7z.002"}}
	svc := &fakeExtractor{groups: map[string]extract.Group{first: g}}
	var calls int
	svc.deleteFn = func(_ context.Context, uid int, got extract.Group) ([]string, []extract.Warning, error) {
		calls++
		if uid != 1000 {
			t.Errorf("uid = %d, want 1000", uid)
		}
		if len(got.Snapshots) != 2 {
			t.Errorf("snapshots = %d, want 2", len(got.Snapshots))
		}
		return []string{first}, []extract.Warning{{
			Code: extract.WarningSourceDeletePartial, Message: "已删除 1/2 个文件",
		}}, nil
	}
	m, id := doneExtractJob(t, svc)
	m.mu.Lock()
	m.jobs[id].Warnings = []Warning{
		{Code: extract.WarningSourceDeleteDenied, Message: "本次不会删除源（无删除权限）"},
		{Code: extract.WarningSourceKeptNoFiles, Message: "包内只有目录，未删除源文件"},
	}
	m.mu.Unlock()

	updated, err := m.RetryDeleteSource(context.Background(), 1000, id, false)
	if err != nil {
		t.Fatalf("retry delete: %v", err)
	}
	if calls != 1 {
		t.Fatalf("DeleteSource calls = %d, want 1", calls)
	}
	if len(updated.Deleted) != 1 || updated.Deleted[0] != first {
		t.Fatalf("deleted = %v", updated.Deleted)
	}
	codes := make(map[string]bool)
	for _, w := range updated.Warnings {
		codes[w.Code] = true
	}
	if codes[extract.WarningSourceDeleteDenied] {
		t.Error("旧删源告警应被替换")
	}
	if !codes[extract.WarningSourceDeletePartial] {
		t.Error("缺少新的删源告警")
	}
	if !codes[extract.WarningSourceKeptNoFiles] {
		t.Error("非删源告警应保留")
	}
}

func TestRetryDeleteSourceRejectsInvalid(t *testing.T) {
	first := "/x/a.7z.001"
	g := testGroup(first, first)
	g.Snapshots = []extract.Snapshot{{Path: first}}
	svc := &fakeExtractor{groups: map[string]extract.Group{first: g}}
	m, id := doneExtractJob(t, svc)

	m.mu.Lock()
	m.jobs[id].State = StateQueued
	m.mu.Unlock()
	var ae *apperr.Error
	if _, err := m.RetryDeleteSource(context.Background(), 1000, id, false); !errors.As(err, &ae) || ae.Code != apperr.CodeJobStateConflict {
		t.Fatalf("queued job err = %v, want JOB_STATE_CONFLICT", err)
	}

	m.mu.Lock()
	m.jobs[id].State = StateDone
	m.jobs[id].Group.Snapshots = nil
	m.mu.Unlock()
	if _, err := m.RetryDeleteSource(context.Background(), 1000, id, false); !errors.As(err, &ae) || ae.Code != apperr.CodeJobStateConflict {
		t.Fatalf("missing snapshots err = %v, want JOB_STATE_CONFLICT", err)
	}

	m.mu.Lock()
	m.jobs[id].Group.Snapshots = []extract.Snapshot{{Path: first}}
	m.mu.Unlock()
	if _, err := m.RetryDeleteSource(context.Background(), 2000, id, false); !errors.As(err, &ae) || ae.Code != apperr.CodeJobNotFound {
		t.Fatalf("other owner err = %v, want JOB_NOT_FOUND", err)
	}
}
