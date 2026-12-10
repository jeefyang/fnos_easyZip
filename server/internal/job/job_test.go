package job

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/extract"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
	"easyzip/internal/store"
)

type fakeExtractor struct {
	mu       sync.Mutex
	groups   map[string]extract.Group
	failures map[string]error
	extract  func(context.Context, extract.Request) (extract.Result, error)
	deleteFn func(context.Context, int, extract.Group) ([]string, []extract.Warning, error)
}

func (f *fakeExtractor) Analyze(_ context.Context, _ int, source string) (extract.Group, error) {
	return f.group(source)
}

func (f *fakeExtractor) ResolveGroup(source string) (extract.Group, error) {
	return f.group(source)
}

func (f *fakeExtractor) SnapshotGroup(*extract.Group) error { return nil }

func (f *fakeExtractor) group(source string) (extract.Group, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failures[source]; err != nil {
		return extract.Group{}, err
	}
	g, ok := f.groups[source]
	if !ok {
		return extract.Group{}, apperr.NotFound()
	}
	return g, nil
}

func (f *fakeExtractor) ResolveBase(_ context.Context, _ int, dest, first string) (string, error) {
	if dest != "" {
		return dest, nil
	}
	return filepath.Dir(first), nil
}

func (f *fakeExtractor) Extract(ctx context.Context, req extract.Request) (extract.Result, error) {
	if f.extract != nil {
		return f.extract(ctx, req)
	}
	return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
}

func (f *fakeExtractor) DeleteSource(ctx context.Context, uid int, group extract.Group) ([]string, []extract.Warning, error) {
	if f.deleteFn != nil {
		return f.deleteFn(ctx, uid, group)
	}
	return nil, nil, nil
}

func testGroup(first string, members ...string) extract.Group {
	if len(members) == 0 {
		members = []string{first}
	}
	return extract.Group{
		First:       first,
		Members:     append([]string(nil), members...),
		Total:       len(members),
		PackageName: paths.PackageStem(filepath.Base(first)),
		IsVolume:    len(members) > 1,
	}
}

func newTestManager(t *testing.T, svc Extractor, access PathChecker, concurrency int) *Manager {
	t.Helper()
	if ac, ok := access.(allowChecker); ok && ac.base == "" {
		ac.base = t.TempDir()
		access = ac
	}
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewManager(st, access, svc, concurrency)
}

type allowChecker struct {
	base string
}

func (allowChecker) Check(_ context.Context, _ int, _ authz.Operation, paths ...string) ([]string, error) {
	return paths, nil
}

func (c allowChecker) CheckPaths(_ context.Context, _ int, op authz.Operation, paths ...string) ([]authz.PathResult, error) {
	out := make([]authz.PathResult, len(paths))
	for i, p := range paths {
		out[i] = authz.PathResult{Path: p}
		if op == authz.OpWrite && c.base != "" {
			out[i].Path = c.base
		}
	}
	return out, nil
}

func (c allowChecker) CheckAccess(_ context.Context, _ int, readPaths, writePaths []string) ([]authz.PathResult, []authz.PathResult, error) {
	read := make([]authz.PathResult, len(readPaths))
	for i, p := range readPaths {
		read[i] = authz.PathResult{Path: p}
	}
	write := make([]authz.PathResult, len(writePaths))
	for i, p := range writePaths {
		write[i] = authz.PathResult{Path: p}
		if c.base != "" {
			write[i].Path = c.base
		}
	}
	return read, write, nil
}

func waitState(t *testing.T, m *Manager, uid int, id string, want State) *Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		j, err := m.Get(uid, id, false)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if j.State == want {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s state = %s, want %s", id, j.State, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNewID(t *testing.T) {
	a := NewID(time.Now())
	b := NewID(time.Now())
	if !ValidID(a) {
		t.Fatalf("invalid id %q", a)
	}
	if a == b {
		t.Fatalf("ids should differ: %q", a)
	}
	if len(a) != 28 {
		t.Fatalf("len = %d, want 28", len(a))
	}
}

func TestSubmitGroupsAndDeduplicates(t *testing.T) {
	first := "/x/a.7z.001"
	g := testGroup(first, first, "/x/a.7z.002")
	svc := &fakeExtractor{groups: map[string]extract.Group{
		first:         g,
		"/x/a.7z.002": g,
	}}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: first}, {Path: "/x/a.7z.002"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(res.Jobs))
	}
	if len(res.Rejected) != 1 || res.Rejected[0].Code != "DUPLICATE_JOB" {
		t.Fatalf("rejected = %+v", res.Rejected)
	}
	j := res.Jobs[0]
	if j.Name != "a" || j.State != StateQueued || j.Order != 1 {
		t.Fatalf("job = %+v", j)
	}
	if len(j.Source) != 2 || j.Volumes == nil || !j.Volumes.IsVolume {
		t.Fatalf("source/volumes = %+v %+v", j.Source, j.Volumes)
	}
	if j.Volumes.First != 1 || j.Volumes.Total != 2 || len(j.Volumes.Missing) != 0 {
		t.Fatalf("volumes numbers = %+v", j.Volumes)
	}
}

func TestSubmitRejectsMissingFirst(t *testing.T) {
	svc := &fakeExtractor{failures: map[string]error{
		"/x/a.7z.001": apperr.New(apperr.CodeMissingVolume, "缺少首卷", "补齐"),
	}}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z.001"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 0 || len(res.Rejected) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if res.Rejected[0].Code != string(apperr.CodeMissingVolume) {
		t.Fatalf("code = %s", res.Rejected[0].Code)
	}
}

func TestSubmitRejectsNonArchive(t *testing.T) {
	svc := &fakeExtractor{}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/notes.txt"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 0 || len(res.Rejected) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if res.Rejected[0].Code != string(apperr.CodeUnsupportedFormat) {
		t.Fatalf("code = %s", res.Rejected[0].Code)
	}
}

type denyReadChecker struct {
	allowChecker
	deny string
}

func (d denyReadChecker) CheckPaths(ctx context.Context, uid int, op authz.Operation, paths ...string) ([]authz.PathResult, error) {
	out, err := d.allowChecker.CheckPaths(ctx, uid, op, paths...)
	if err != nil {
		return out, err
	}
	if op == authz.OpRead {
		for i := range out {
			if out[i].Path == d.deny {
				out[i].Err = apperr.New(apperr.CodeACLDenied, "没有权限", "重新授权")
			}
		}
	}
	return out, nil
}

func (d denyReadChecker) CheckAccess(ctx context.Context, uid int, readPaths, writePaths []string) ([]authz.PathResult, []authz.PathResult, error) {
	read, write, err := d.allowChecker.CheckAccess(ctx, uid, readPaths, writePaths)
	if err != nil {
		return nil, nil, err
	}
	for i, p := range readPaths {
		if p == d.deny {
			read[i].Err = apperr.New(apperr.CodeACLDenied, "没有权限", "重新授权")
		}
	}
	return read, write, nil
}

func TestSubmitRejectsOnlyDeniedItem(t *testing.T) {
	svc := &fakeExtractor{groups: map[string]extract.Group{
		"/x/a.7z": testGroup("/x/a.7z"),
		"/x/b.7z": testGroup("/x/b.7z"),
	}}
	checker := denyReadChecker{allowChecker: allowChecker{base: t.TempDir()}, deny: "/x/a.7z"}
	m := newTestManager(t, svc, checker, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z"}, {Path: "/x/b.7z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 1 || res.Jobs[0].Name != "b" {
		t.Fatalf("jobs = %+v", res.Jobs)
	}
	if len(res.Rejected) != 1 || res.Rejected[0].Code != string(apperr.CodeACLDenied) {
		t.Fatalf("rejected = %+v", res.Rejected)
	}
}

func TestQueueConcurrencyAndRoundRobin(t *testing.T) {
	started := make(chan string, 10)
	release := make(chan struct{})
	var mu sync.Mutex
	running := 0
	maxRunning := 0
	svc := &fakeExtractor{
		groups: map[string]extract.Group{
			"/x/a.7z": testGroup("/x/a.7z"),
			"/x/b.7z": testGroup("/x/b.7z"),
			"/x/c.7z": testGroup("/x/c.7z"),
		},
	}
	svc.extract = func(ctx context.Context, req extract.Request) (extract.Result, error) {
		mu.Lock()
		running++
		if running > maxRunning {
			maxRunning = running
		}
		mu.Unlock()
		started <- req.JobID
		select {
		case <-release:
		case <-ctx.Done():
			mu.Lock()
			running--
			mu.Unlock()
			return extract.Result{}, ctx.Err()
		}
		mu.Lock()
		running--
		mu.Unlock()
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 2)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z"}, {Path: "/x/b.7z"}, {Path: "/x/c.7z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 3 {
		t.Fatalf("jobs = %d", len(res.Jobs))
	}
	first := <-started
	second := <-started
	early := map[string]bool{first: true, second: true}
	if !early[res.Jobs[0].ID] || !early[res.Jobs[1].ID] {
		t.Fatalf("first two = %s,%s want %s,%s", first, second, res.Jobs[0].ID, res.Jobs[1].ID)
	}
	select {
	case id := <-started:
		t.Fatalf("third job started too early: %s", id)
	case <-time.After(150 * time.Millisecond):
	}
	release <- struct{}{}
	third := <-started
	if third != res.Jobs[2].ID {
		t.Fatalf("third = %s, want %s", third, res.Jobs[2].ID)
	}
	release <- struct{}{}
	release <- struct{}{}
	for _, j := range res.Jobs {
		waitState(t, m, 1000, j.ID, StateDone)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxRunning != 2 {
		t.Fatalf("max running = %d, want 2", maxRunning)
	}
}

func TestRoundRobinAcrossUsers(t *testing.T) {
	started := make(chan int, 10)
	release := make(chan struct{})
	svc := &fakeExtractor{groups: map[string]extract.Group{
		"/x/a1.7z": testGroup("/x/a1.7z"),
		"/x/a2.7z": testGroup("/x/a2.7z"),
		"/x/b1.7z": testGroup("/x/b1.7z"),
		"/x/b2.7z": testGroup("/x/b2.7z"),
	}}
	svc.extract = func(ctx context.Context, req extract.Request) (extract.Result, error) {
		started <- req.UID
		select {
		case <-release:
		case <-ctx.Done():
			return extract.Result{}, ctx.Err()
		}
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	ctx := context.Background()
	if _, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/a1.7z"}, {Path: "/x/a2.7z"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Submit(ctx, 2000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/b1.7z"}, {Path: "/x/b2.7z"}}}); err != nil {
		t.Fatal(err)
	}
	m.Start(ctx)
	defer m.Stop()
	if uid := <-started; uid != 1000 {
		t.Fatalf("first uid = %d, want 1000", uid)
	}
	release <- struct{}{}
	if uid := <-started; uid != 2000 {
		t.Fatalf("second uid = %d, want 2000 (round-robin)", uid)
	}
}

func TestCancelWinsOverLateSuccess(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	svc := &fakeExtractor{groups: map[string]extract.Group{"/x/a.7z": testGroup("/x/a.7z")}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		started <- struct{}{}
		<-release
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/a.7z"}}})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	j, err := m.Cancel(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelling {
		t.Fatalf("state = %s, want cancelling", j.State)
	}
	release <- struct{}{}
	j = waitState(t, m, 1000, res.Jobs[0].ID, StateCancelled)
	if j.EndedAt == nil {
		t.Fatal("cancelled job should have endedAt")
	}
}

func TestCancelQueued(t *testing.T) {
	svc := &fakeExtractor{groups: map[string]extract.Group{"/x/a.7z": testGroup("/x/a.7z")}}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/a.7z"}}})
	if err != nil {
		t.Fatal(err)
	}
	j, err := m.Cancel(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelled || j.EndedAt == nil {
		t.Fatalf("job = %+v", j)
	}
}

func TestCancelRunning(t *testing.T) {
	started := make(chan struct{}, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{"/x/a.7z": testGroup("/x/a.7z")}}
	svc.extract = func(ctx context.Context, req extract.Request) (extract.Result, error) {
		started <- struct{}{}
		<-ctx.Done()
		return extract.Result{}, ctx.Err()
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/a.7z"}}})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	j, err := m.Cancel(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelling {
		t.Fatalf("state = %s, want cancelling", j.State)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateCancelled)
}

func TestRetryMovesToFront(t *testing.T) {
	svc := &fakeExtractor{groups: map[string]extract.Group{
		"/x/a.7z": testGroup("/x/a.7z"),
		"/x/b.7z": testGroup("/x/b.7z"),
	}}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z"}, {Path: "/x/b.7z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bad := res.Jobs[0]
	m.mu.Lock()
	m.jobs[bad.ID].State = StateFailed
	m.jobs[bad.ID].Error = &Error{Code: "ENGINE_FAILED", Message: "boom"}
	m.mu.Unlock()
	retried, err := m.Retry(context.Background(), 1000, bad.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if retried.State != StateQueued || retried.Error != nil {
		t.Fatalf("job = %+v", retried)
	}
	if retried.Order >= res.Jobs[1].Order {
		t.Fatalf("retry order = %d, other = %d", retried.Order, res.Jobs[1].Order)
	}
}

func TestReorderAndFixedOrder(t *testing.T) {
	svc := &fakeExtractor{groups: map[string]extract.Group{
		"/x/a.7z": testGroup("/x/a.7z"),
		"/x/b.7z": testGroup("/x/b.7z"),
		"/x/c.7z": testGroup("/x/c.7z"),
	}}
	m := newTestManager(t, svc, allowChecker{}, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z"}, {Path: "/x/b.7z"}, {Path: "/x/c.7z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{res.Jobs[2].ID, res.Jobs[0].ID}
	jobs, err := m.Reorder(1000, ids)
	if err != nil {
		t.Fatal(err)
	}
	order := map[string]int{}
	for _, j := range jobs {
		order[j.ID] = j.Order
	}
	if order[ids[0]] != 1 || order[ids[1]] != 2 {
		t.Fatalf("order = %+v", order)
	}
	m.mu.Lock()
	m.jobs[res.Jobs[1].ID].State = StateRunning
	m.mu.Unlock()
	_, err = m.Reorder(1000, []string{res.Jobs[1].ID})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeOrderFixed {
		t.Fatalf("err = %v, want ORDER_FIXED", err)
	}
}

func TestClearFinishedAndReload(t *testing.T) {
	svc := &fakeExtractor{groups: map[string]extract.Group{
		"/x/a.7z": testGroup("/x/a.7z"),
		"/x/b.7z": testGroup("/x/b.7z"),
		"/x/c.7z": testGroup("/x/c.7z"),
	}}
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, allowChecker{base: t.TempDir()}, svc, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: "/x/a.7z"}, {Path: "/x/b.7z"}, {Path: "/x/c.7z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.jobs[res.Jobs[0].ID].State = StateDone
	m.jobs[res.Jobs[1].ID].State = StateFailed
	m.mu.Unlock()
	removed, err := m.ClearFinished(1000, "mine", false)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	m2 := NewManager(st, allowChecker{base: t.TempDir()}, svc, 2)
	list, err := m2.List(context.Background(), 1000, false, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Jobs) != 1 || list.Jobs[0].ID != res.Jobs[2].ID {
		t.Fatalf("list = %+v", list.Jobs)
	}
}

func TestPersistenceRestoresGroupSnapshot(t *testing.T) {
	first := "/x/a.7z.001"
	second := "/x/a.7z.002"
	g := testGroup(first, first, second)
	g.Snapshots = []extract.Snapshot{{Path: first, Size: 10, HasID: true}}
	svc := &fakeExtractor{groups: map[string]extract.Group{first: g}}
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, allowChecker{base: t.TempDir()}, svc, 2)
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(st, allowChecker{base: t.TempDir()}, svc, 2)
	j, err := m2.Get(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.Group == nil || j.Group.First != first || len(j.Group.Snapshots) != 1 {
		t.Fatalf("group = %+v", j.Group)
	}
	if j.BaseDir == "" {
		t.Fatal("base dir should be restored")
	}
}

func TestResolveOptions(t *testing.T) {
	smart := false
	opts, err := resolveOptions(Defaults{}, &Options{SmartExtract: &smart})
	if err != nil {
		t.Fatal(err)
	}
	if opts.smart || opts.destMode != "here" || opts.overwrite != "rename" || !opts.tryVault {
		t.Fatalf("opts = %+v", opts)
	}
	rel := "relative"
	if _, err := resolveOptions(Defaults{DestMode: strPtr("custom"), Dest: &rel}, nil); err == nil {
		t.Fatal("relative custom dest should fail")
	}
	if _, err := resolveOptions(Defaults{Overwrite: strPtr("replace")}, nil); err == nil {
		t.Fatal("non-rename overwrite should fail")
	}
}

func strPtr(s string) *string { return &s }

type allowAll struct{}

func (allowAll) CheckUserACL(_ context.Context, _ int, in []string) ([]platform.ACL, error) {
	out := make([]platform.ACL, len(in))
	for i, p := range in {
		out[i] = platform.ACL{Path: p, Readable: true, Writable: true, Deletable: true}
	}
	return out, nil
}

func TestAutoRetryTransientOnce(t *testing.T) {
	var calls int32
	svc := &fakeExtractor{groups: map[string]extract.Group{"/x/a.7z": testGroup("/x/a.7z")}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			ae := apperr.New(apperr.CodeEngineFailed, "解压引擎执行失败", "重试")
			ae.Detail = "device or resource busy"
			return extract.Result{}, ae
		}
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.retryDelay = 10 * time.Millisecond
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: "/x/a.7z"}}})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	if j.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", j.Attempts)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestScanGroupsFirstLevel(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.7z.001", "a.7z.002", "b.zip", "b.z01", "c.txt", "d.r00"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	access := authz.New(paths.NewGuard([]string{root}), allowAll{})
	m := NewManager(nil, access, nil, 2)
	res, err := m.Scan(context.Background(), 1000, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Packages) != 3 {
		t.Fatalf("packages = %+v", res.Packages)
	}
	byName := map[string]ScanPackage{}
	for _, p := range res.Packages {
		byName[p.Name] = p
	}
	if p := byName["a"]; !p.IsVolume || p.Total != 2 {
		t.Fatalf("a = %+v", p)
	}
	if p := byName["b"]; !p.IsVolume || p.Total != 2 {
		t.Fatalf("b = %+v", p)
	}
	if p := byName["d"]; !p.MissingFirst {
		t.Fatalf("d = %+v", p)
	}
	if _, ok := byName["c"]; ok {
		t.Fatal("c.txt should be skipped")
	}
}
