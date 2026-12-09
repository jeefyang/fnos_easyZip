package job

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/compress"
	"easyzip/internal/store"
)

type fakeCompressor struct {
	mu    sync.Mutex
	calls int
	reqs  []compress.Request
	fn    func(context.Context, compress.Request) (compress.Result, error)
}

func (f *fakeCompressor) Compress(ctx context.Context, req compress.Request) (compress.Result, error) {
	f.mu.Lock()
	f.calls++
	f.reqs = append(f.reqs, req)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return compress.Result{Dest: req.Dest}, nil
}

func newCompressManager(t *testing.T) (*Manager, *fakeCompressor, string) {
	t.Helper()
	base := t.TempDir()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, allowChecker{base: base}, nil, 1)
	fc := &fakeCompressor{}
	m.SetCompressor(fc)
	return m, fc, base
}

func TestSubmitCompressRunsAndPassesOptions(t *testing.T) {
	m, fc, base := newCompressManager(t)
	m.Start(context.Background())
	defer m.Stop()
	src := filepath.Join(base, "src.txt")
	dest := filepath.Join(base, "out.7z")
	pw := "secret"

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind: "compress", Sources: []string{src}, Dest: dest, Format: "7z",
		Level: 7, Password: &pw, SplitSize: 1000 * 1000, TestAfter: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 1 || res.Jobs[0].Kind != KindCompress || res.Jobs[0].State != StateQueued {
		t.Fatalf("jobs = %+v", res.Jobs)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	if j.Dest == nil || *j.Dest != dest {
		t.Fatalf("dest = %v", j.Dest)
	}
	fc.mu.Lock()
	req := fc.reqs[0]
	fc.mu.Unlock()
	if req.Format != "7z" || req.Level != 7 || req.SplitSize != "1000000" ||
		req.Password != "secret" || !req.TestAfter || req.Dest != dest {
		t.Fatalf("compress request = %+v", req)
	}
}

func TestSubmitCompressValidation(t *testing.T) {
	m, _, base := newCompressManager(t)
	src := filepath.Join(base, "src.txt")
	cases := []struct {
		name string
		req  SubmitRequest
		code apperr.Code
	}{
		{"bad format", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.rar"), Format: "rar"}, apperr.CodeUnsupportedFormat},
		{"split on gz", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.gz"), Format: "gz", SplitSize: 1}, apperr.CodeSplitUnsupported},
		{"delete source", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.7z"), Format: "7z", DeleteSource: true}, apperr.CodeInvalidRequest},
		{"relative dest", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: "a.7z", Format: "7z"}, apperr.CodeInvalidRequest},
		{"no sources", SubmitRequest{Kind: "compress", Dest: filepath.Join(base, "a.7z"), Format: "7z"}, apperr.CodeInvalidRequest},
		{"bad method", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.7z"), Format: "7z", Method: "bzip2"}, apperr.CodeInvalidRequest},
		{"bad level", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.7z"), Format: "7z", Level: 10}, apperr.CodeInvalidRequest},
		{"password on gz", SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "a.gz"), Format: "gz", Password: strPtr("pw")}, apperr.CodeInvalidRequest},
	}
	for _, tc := range cases {
		_, err := m.Submit(context.Background(), 1000, tc.req)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != tc.code {
			t.Errorf("%s: err = %v, want %s", tc.name, err, tc.code)
		}
	}
}

func TestSubmitCompressDuplicateDest(t *testing.T) {
	m, _, base := newCompressManager(t)
	src := filepath.Join(base, "src.txt")
	req := SubmitRequest{Kind: "compress", Sources: []string{src}, Dest: filepath.Join(base, "out.7z"), Format: "7z"}
	if _, err := m.Submit(context.Background(), 1000, req); err != nil {
		t.Fatal(err)
	}
	_, err := m.Submit(context.Background(), 1000, req)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeDuplicateJob {
		t.Fatalf("err = %v, want DUPLICATE_JOB", err)
	}
}

func TestCancelRunningCompress(t *testing.T) {
	m, fc, base := newCompressManager(t)
	fc.fn = func(ctx context.Context, _ compress.Request) (compress.Result, error) {
		<-ctx.Done()
		return compress.Result{}, apperr.New(apperr.CodeJobCancelled, "已取消", "重新提交")
	}
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind: "compress", Sources: []string{filepath.Join(base, "src.txt")},
		Dest: filepath.Join(base, "out.zip"), Format: "zip",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateRunning)
	j, err := m.Cancel(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelling {
		t.Fatalf("state = %s", j.State)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateCancelled)
}

func TestRecoverRunningCompressCleansPart(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(40)
	part := filepath.Join(base, "out.7z.easyzip-part")
	writeFile(t, part, "partial")
	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindCompress, State: StateRunning,
		Name: "out.7z", Source: []string{filepath.Join(base, "src")},
		BaseDir: base, PartPath: part, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateFailed || j.Error == nil || j.Error.Code != string(apperr.CodeInterrupted) {
		t.Fatalf("job = %+v", j)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part should be removed: %v", err)
	}
}

func TestRecoverQueuedEncryptedCompressFails(t *testing.T) {
	m := newRecoveryManager(t)
	id := testJobID(41)
	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindCompress, State: StateQueued,
		Name: "out.7z", Source: []string{"/x/src"}, Dest: strPtr("/x/out.7z"),
		PasswordSet: true, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateFailed || j.Error == nil || j.Error.Code != string(apperr.CodePasswordRequired) {
		t.Fatalf("job = %+v", j)
	}
}

func TestRetryCompressNeedsPassword(t *testing.T) {
	m := newRecoveryManager(t)
	id := testJobID(42)
	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindCompress, State: StateFailed,
		Name: "out.7z", Source: []string{"/x/src"}, Dest: strPtr("/x/out.7z"),
		PasswordSet: true, Error: &Error{Code: "X"}, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.ensureLoadedLocked(1000); err != nil {
		t.Fatal(err)
	}
	_, err := m.Retry(context.Background(), 1000, id, false)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodePasswordRequired {
		t.Fatalf("err = %v, want PASSWORD_REQUIRED", err)
	}
}
