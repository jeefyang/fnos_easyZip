package job

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
	"easyzip/internal/store"
)

func testJobID(n int) string { return fmt.Sprintf("j_%026d", n) }

func newRecoveryManager(t *testing.T) *Manager {
	t.Helper()
	return newRecoveryManagerWithAccess(t, allowChecker{})
}

func newRecoveryManagerWithAccess(t *testing.T, access PathChecker) *Manager {
	t.Helper()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewManager(st, access, nil, 1)
}

func seedJobs(t *testing.T, m *Manager, uid int, jobs ...*Job) {
	t.Helper()
	f := jobsFile{Version: jobsFileVersion, Jobs: make([]jobRecord, 0, len(jobs))}
	for _, j := range jobs {
		f.Jobs = append(f.Jobs, toRecord(j))
	}
	if err := m.st.WriteJSON(strconv.Itoa(uid), store.FileJobs, f); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist: %v", path, err)
	}
}

func tempOf(t *testing.T, base, id string) string {
	t.Helper()
	p, err := extract.TempDir(base, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRecoverExtractingMarksInterruptedAndCleansTemp(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(1)
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "partial.bin"), "x")
	source := filepath.Join(base, "pkg.zip")
	writeFile(t, source, "source")

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseExtracting), Name: "pkg",
		Source: []string{source}, BaseDir: base, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateFailed || j.Error == nil || j.Error.Code != string(apperr.CodeInterrupted) {
		t.Fatalf("job = %+v", j)
	}
	mustNotExist(t, temp)
	mustExist(t, source)
}

func TestRecoverExtractedRedoesLanding(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(2)
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "X", "a.txt"), "a")

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseExtracted), Name: "pkg",
		Source: []string{filepath.Join(base, "pkg.zip")}, BaseDir: base,
		SmartExtract: true, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	want := filepath.Join(base, "X")
	if j == nil || j.State != StateDone || j.Dest == nil || *j.Dest != want {
		t.Fatalf("job = %+v", j)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustNotExist(t, temp)
	if len(j.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %+v", j.Warnings)
	}
}

func TestRecoverLandingFinalExistsMarksLanded(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(3)
	final := filepath.Join(base, "X")
	writeFile(t, filepath.Join(final, "a.txt"), "a")
	source := filepath.Join(base, "pkg.zip")
	writeFile(t, source, "source")
	// 最终路径已存在时，遗留的临时目录也应被清掉。
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "stale.bin"), "x")
	dest := final

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseLanding), Name: "pkg",
		Source: []string{source}, BaseDir: base, Dest: &dest,
		DeleteSource: true, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateDone || j.Error != nil {
		t.Fatalf("job = %+v", j)
	}
	if !hasWarning(j, extract.WarningSourceDeleteInterrupted) {
		t.Fatalf("warnings = %+v", j.Warnings)
	}
	mustExist(t, filepath.Join(final, "a.txt"))
	mustExist(t, source)
	mustNotExist(t, temp)
}

func TestRecoverLandingRedoesRename(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(4)
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "X", "a.txt"), "a")

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseLanding), Name: "pkg",
		Source: []string{filepath.Join(base, "pkg.zip")}, BaseDir: base,
		SmartExtract: true, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	want := filepath.Join(base, "X")
	if j == nil || j.State != StateDone || j.Dest == nil || *j.Dest != want {
		t.Fatalf("job = %+v", j)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustNotExist(t, temp)
}

func TestRecoverLandingMissingBothMarksInterrupted(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(5)
	dest := filepath.Join(base, "X")

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseLanding), Name: "pkg",
		Source: []string{filepath.Join(base, "pkg.zip")}, BaseDir: base,
		Dest: &dest, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateFailed || j.Error == nil || j.Error.Code != string(apperr.CodeInterrupted) {
		t.Fatalf("job = %+v", j)
	}
	mustNotExist(t, dest)
}

func TestRecoverLandedAndDeletingMarkDone(t *testing.T) {
	cases := []struct {
		name        string
		phase       extract.Phase
		delete      bool
		wantWarning bool
	}{
		{"landed-no-delete", extract.PhaseLanded, false, false},
		{"landed-delete", extract.PhaseLanded, true, true},
		{"deleting", extract.PhaseDeleting, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newRecoveryManager(t)
			base := t.TempDir()
			id := testJobID(6)
			source := filepath.Join(base, "pkg.zip")
			writeFile(t, source, "source")
			final := filepath.Join(base, "pkg")
			writeFile(t, filepath.Join(final, "a.txt"), "a")
			dest := final

			seedJobs(t, m, 1000, &Job{
				ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
				Phase: phaseString(tc.phase), Name: "pkg", Source: []string{source},
				BaseDir: base, Dest: &dest, DeleteSource: tc.delete,
				Deleted: []string{source}, Order: 1, CreatedAt: time.Now().UTC(),
			})
			if err := m.recoverLocked(); err != nil {
				t.Fatal(err)
			}
			j := m.jobs[id]
			if j == nil || j.State != StateDone || j.Error != nil {
				t.Fatalf("job = %+v", j)
			}
			if got := hasWarning(j, extract.WarningSourceDeleteInterrupted); got != tc.wantWarning {
				t.Fatalf("warning = %v, want %v: %+v", got, tc.wantWarning, j.Warnings)
			}
			if tc.phase == extract.PhaseDeleting && len(j.Deleted) != 1 {
				t.Fatalf("deleted = %+v", j.Deleted)
			}
			mustExist(t, source)
		})
	}
}

func TestRecoverCancellingCleansTemp(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(7)
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "partial.bin"), "x")
	source := filepath.Join(base, "pkg.zip")
	writeFile(t, source, "source")

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateCancelling,
		Phase: phaseString(extract.PhaseExtracting), Name: "pkg",
		Source: []string{source}, BaseDir: base,
		Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateCancelled || j.EndedAt == nil {
		t.Fatalf("job = %+v", j)
	}
	mustNotExist(t, temp)
	mustExist(t, source)
}

func TestRecoverWaitingPasswordResetsTried(t *testing.T) {
	m := newRecoveryManager(t)
	id := testJobID(8)
	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateWaitingPassword,
		Phase: phaseString(extract.PhaseExtracting), Name: "pkg",
		PasswordTried: 3, Order: 7, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateWaitingPassword || j.PasswordTried != 0 || j.Phase != nil {
		t.Fatalf("job = %+v", j)
	}
	if j.Order != 7 {
		t.Fatalf("order = %d, want 7", j.Order)
	}
}

func TestRecoverQueuedClearsStalePhase(t *testing.T) {
	m := newRecoveryManager(t)
	id := testJobID(9)
	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateQueued,
		Phase: phaseString(extract.PhaseExtracting), Name: "pkg",
		Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateQueued || j.Phase != nil {
		t.Fatalf("job = %+v", j)
	}
}

func TestPruneHistoryKeepsNewest(t *testing.T) {
	m := newRecoveryManager(t)
	m.maxHistory = 5
	uid := 1000
	now := time.Now().UTC()
	var jobs []*Job
	for i := 0; i < 8; i++ {
		ended := now.Add(time.Duration(i) * time.Second)
		jobs = append(jobs, &Job{
			ID: testJobID(100 + i), OwnerUID: uid, Kind: KindExtract,
			State: StateDone, Name: "pkg", Order: i + 1,
			CreatedAt: ended, EndedAt: &ended,
		})
	}
	seedJobs(t, m, uid, jobs...)
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	if got := len(m.userJobs[uid]); got != 5 {
		t.Fatalf("history = %d, want 5", got)
	}
	for i := 0; i < 3; i++ {
		if _, ok := m.jobs[testJobID(100+i)]; ok {
			t.Fatalf("oldest job %d should be pruned", i)
		}
	}
	for i := 3; i < 8; i++ {
		if _, ok := m.jobs[testJobID(100+i)]; !ok {
			t.Fatalf("job %d should be kept", i)
		}
	}
	// 淘汰结果必须落盘，重启后不会重新出现。
	var f jobsFile
	found, err := m.st.ReadJSON(strconv.Itoa(uid), store.FileJobs, &f)
	if err != nil || !found {
		t.Fatalf("read shard: found=%v err=%v", found, err)
	}
	if len(f.Jobs) != 5 {
		t.Fatalf("persisted jobs = %d, want 5", len(f.Jobs))
	}
}

func TestWatchdogMarksStalled(t *testing.T) {
	first := "/x/stall.zip"
	g := testGroup(first)
	started := make(chan struct{})
	var once sync.Once
	svc := &fakeExtractor{
		groups: map[string]extract.Group{first: g},
		extract: func(ctx context.Context, _ extract.Request) (extract.Result, error) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return extract.Result{}, ctx.Err()
		},
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.stallTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	res, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil || len(res.Jobs) != 1 {
		t.Fatalf("submit: res=%+v err=%v", res, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateFailed)
	if j.Error == nil || j.Error.Code != string(apperr.CodeStalled) {
		t.Fatalf("error = %+v", j.Error)
	}
}

func TestWaitRunningOnlyWaitsRunning(t *testing.T) {
	first := "/x/wait.zip"
	g := testGroup(first)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	svc := &fakeExtractor{
		groups: map[string]extract.Group{first: g},
		extract: func(ctx context.Context, _ extract.Request) (extract.Result, error) {
			once.Do(func() { close(started) })
			select {
			case <-release:
			case <-ctx.Done():
				return extract.Result{}, ctx.Err()
			}
			return extract.Result{Target: "/x/out", Files: 1}, nil
		},
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	res, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil || len(res.Jobs) != 1 {
		t.Fatalf("submit: res=%+v err=%v", res, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
	short, shortCancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer shortCancel()
	if err := m.WaitRunning(short); err == nil {
		t.Fatal("WaitRunning should wait while a job is running")
	}
	close(release)
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	long, longCancel := context.WithTimeout(ctx, time.Second)
	defer longCancel()
	if err := m.WaitRunning(long); err != nil {
		t.Fatalf("WaitRunning after finish: %v", err)
	}
}

func hasWarning(j *Job, code string) bool {
	for _, w := range j.Warnings {
		if w.Code == code {
			return true
		}
	}
	return false
}

func TestDiskFullIsNotTransient(t *testing.T) {
	err := apperr.New(apperr.CodeDiskFull, "磁盘空间不足", "清理空间后重试")
	if isTransient(err) {
		t.Fatal("DISK_FULL must not be auto-retried")
	}
}

func TestManagerDefaults(t *testing.T) {
	m := newRecoveryManager(t)
	if m.stallTimeout != 30*time.Minute {
		t.Fatalf("stallTimeout = %v, want 30m", m.stallTimeout)
	}
	if m.maxHistory != 10000 {
		t.Fatalf("maxHistory = %d, want 10000", m.maxHistory)
	}
	if m.tempSample != 30*time.Second {
		t.Fatalf("tempSample = %v, want 30s", m.tempSample)
	}
}

func TestListPaginationAcrossHistory(t *testing.T) {
	m := newRecoveryManager(t)
	uid := 1000
	base := time.Now().UTC().Add(-time.Minute)
	var jobs []*Job
	for i := 0; i < 5; i++ {
		ended := base.Add(time.Duration(i) * time.Second)
		jobs = append(jobs, &Job{
			ID: testJobID(200 + i), OwnerUID: uid, Kind: KindExtract,
			State: StateDone, Name: "pkg", Order: i + 1,
			CreatedAt: ended, EndedAt: &ended,
		})
	}
	seedJobs(t, m, uid, jobs...)
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}

	page1, err := m.List(context.Background(), uid, false, ListOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Jobs) != 2 || page1.Jobs[0].ID != testJobID(204) || page1.Jobs[1].ID != testJobID(203) {
		t.Fatalf("page1 = %+v", page1.Jobs)
	}
	if page1.NextCursor == "" {
		t.Fatal("page1 should have a cursor")
	}
	page2, err := m.List(context.Background(), uid, false, ListOptions{Limit: 2, Cursor: page1.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Jobs) != 2 || page2.Jobs[0].ID != testJobID(202) || page2.Jobs[1].ID != testJobID(201) {
		t.Fatalf("page2 = %+v", page2.Jobs)
	}
	page3, err := m.List(context.Background(), uid, false, ListOptions{Limit: 2, Cursor: page2.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(page3.Jobs) != 1 || page3.Jobs[0].ID != testJobID(200) || page3.NextCursor != "" {
		t.Fatalf("page3 = %+v cursor=%q", page3.Jobs, page3.NextCursor)
	}
}

// TestRestartConvergesAllPhases 模拟进程在四个阶段退出：Stop 不收敛 running，
// 重新打开同一数据目录后由启动恢复按 phase 矩阵收敛。
func TestRestartConvergesAllPhases(t *testing.T) {
	cases := []struct {
		name         string
		phase        extract.Phase
		deleteSource bool
		wantState    State
		wantWarning  bool
		wantFinal    bool
	}{
		{"extracting", extract.PhaseExtracting, false, StateFailed, false, false},
		{"extracted", extract.PhaseExtracted, false, StateDone, false, true},
		{"extracted-delete", extract.PhaseExtracted, true, StateDone, true, true},
		{"landing", extract.PhaseLanding, false, StateDone, false, true},
		{"landed", extract.PhaseLanded, true, StateDone, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first := "/x/restart.zip"
			g := testGroup(first)
			started := make(chan struct{})
			var once sync.Once
			svc := &fakeExtractor{
				groups: map[string]extract.Group{first: g},
				extract: func(ctx context.Context, req extract.Request) (extract.Result, error) {
					base := req.DestDir
					temp, err := extract.TempDir(base, req.JobID)
					if err != nil {
						t.Errorf("temp dir: %v", err)
						return extract.Result{}, err
					}
					switch tc.phase {
					case extract.PhaseExtracting:
						writeFile(t, filepath.Join(temp, "partial.bin"), "x")
					case extract.PhaseExtracted, extract.PhaseLanding:
						writeFile(t, filepath.Join(temp, "X", "a.txt"), "a")
					case extract.PhaseLanded:
						final := filepath.Join(base, "X")
						writeFile(t, filepath.Join(final, "a.txt"), "a")
						req.OnTarget(final, 0, 0, false)
					}
					req.OnPhase(tc.phase)
					once.Do(func() { close(started) })
					<-ctx.Done()
					return extract.Result{}, ctx.Err()
				},
			}
			m := newTestManager(t, svc, allowChecker{}, 1)
			ctx := context.Background()
			m.Start(ctx)
			defer m.Stop()

			res, err := m.Submit(ctx, 1000, SubmitRequest{
				Kind:     "extract",
				Items:    []Item{{Path: first}},
				Defaults: Defaults{DeleteSource: boolPtr(tc.deleteSource)},
			})
			if err != nil || len(res.Jobs) != 1 {
				t.Fatalf("submit: res=%+v err=%v", res, err)
			}
			id := res.Jobs[0].ID
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("job did not start")
			}
			base := m.jobs[id].BaseDir
			temp := tempOf(t, base, id)
			if tc.phase != extract.PhaseLanded {
				mustExist(t, temp)
			}
			m.Stop()

			// 换一个 Manager 实例，等价于新进程重新打开数据目录。
			st2, err := store.New(m.st.Root())
			if err != nil {
				t.Fatal(err)
			}
			m2 := NewManager(st2, allowChecker{}, nil, 1)
			if err := m2.recoverLocked(); err != nil {
				t.Fatal(err)
			}
			j := m2.jobs[id]
			if j == nil || j.State != tc.wantState {
				t.Fatalf("job after restart = %+v, want state %s", j, tc.wantState)
			}
			if tc.wantState == StateFailed {
				if j.Error == nil || j.Error.Code != string(apperr.CodeInterrupted) {
					t.Fatalf("error = %+v", j.Error)
				}
			}
			if got := hasWarning(j, extract.WarningSourceDeleteInterrupted); got != tc.wantWarning {
				t.Fatalf("warning = %v, want %v: %+v", got, tc.wantWarning, j.Warnings)
			}
			mustNotExist(t, temp)
			if tc.wantFinal {
				mustExist(t, filepath.Join(base, "X", "a.txt"))
			}
		})
	}
}

func boolPtr(v bool) *bool { return &v }

type denyWriteChecker struct{ allowChecker }

func (denyWriteChecker) CheckPaths(_ context.Context, _ int, op authz.Operation, paths ...string) ([]authz.PathResult, error) {
	out := make([]authz.PathResult, len(paths))
	for i, p := range paths {
		out[i] = authz.PathResult{Path: p}
		if op == authz.OpWrite {
			out[i].Err = apperr.New(apperr.CodeACLDenied, "没有写权限", "检查目录权限")
		}
	}
	return out, nil
}

func TestRecoverFailsJobsWhenBaseDenied(t *testing.T) {
	m := newRecoveryManagerWithAccess(t, denyWriteChecker{})
	base := t.TempDir()
	runningID := testJobID(50)
	cancellingID := testJobID(53)
	runningTemp := tempOf(t, base, runningID)
	cancellingTemp := tempOf(t, base, cancellingID)
	writeFile(t, filepath.Join(runningTemp, "partial.bin"), "x")
	writeFile(t, filepath.Join(cancellingTemp, "partial.bin"), "x")

	seedJobs(t, m, 1000,
		&Job{
			ID: runningID, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
			Phase: phaseString(extract.PhaseExtracting), Name: "pkg",
			Source: []string{filepath.Join(base, "a.zip")}, BaseDir: base,
			Order: 1, CreatedAt: time.Now().UTC(),
		},
		&Job{
			ID: cancellingID, OwnerUID: 1000, Kind: KindExtract, State: StateCancelling,
			Phase: phaseString(extract.PhaseExtracting), Name: "pkg2",
			Source: []string{filepath.Join(base, "b.zip")}, BaseDir: base,
			Order: 2, CreatedAt: time.Now().UTC(),
		},
	)
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	running := m.jobs[runningID]
	if running == nil || running.State != StateFailed || running.Error == nil ||
		running.Error.Code != string(apperr.CodeACLDenied) {
		t.Fatalf("running job = %+v", running)
	}
	cancelling := m.jobs[cancellingID]
	if cancelling == nil || cancelling.State != StateCancelled {
		t.Fatalf("cancelling job = %+v", cancelling)
	}
	// 未通过授权时绝不碰磁盘：临时目录保留，供权限恢复后重试清理。
	mustExist(t, runningTemp)
	mustExist(t, cancellingTemp)
}

func TestRecoverQuarantinesCorruptShard(t *testing.T) {
	m := newRecoveryManager(t)
	uid := 1000
	if err := m.st.Write(strconv.Itoa(uid), store.FileJobs, []byte("{")); err != nil {
		t.Fatal(err)
	}
	if err := m.recoverLocked(); err != nil {
		t.Fatalf("corrupt shard should be quarantined, not fatal: %v", err)
	}
	if len(m.jobs) != 0 {
		t.Fatalf("jobs = %+v", m.jobs)
	}
	entries, err := os.ReadDir(filepath.Join(m.st.Root(), "users", strconv.Itoa(uid)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "jobs.json.bad-") {
			found = true
		}
	}
	if !found {
		t.Fatal("corrupt jobs.json was not quarantined")
	}
}

func TestApplyTempSample(t *testing.T) {
	now := time.Now()
	j := &Job{}
	if !applyTempSample(j, 4, now) {
		t.Fatal("first sample should detect growth from zero")
	}
	if !j.LastProgressAt.Equal(now) {
		t.Fatalf("LastProgressAt = %v, want %v", j.LastProgressAt, now)
	}
	if applyTempSample(j, 4, now) {
		t.Fatal("same size should not count as progress")
	}
	if !applyTempSample(j, 9, now.Add(time.Second)) {
		t.Fatal("size growth should count as progress")
	}
}

func TestRecoverLandingRejectsForeignTarget(t *testing.T) {
	m := newRecoveryManager(t)
	base := t.TempDir()
	id := testJobID(52)
	final := filepath.Join(base, "X")
	writeFile(t, filepath.Join(final, "foreign.txt"), "foreign")
	temp := tempOf(t, base, id)
	writeFile(t, filepath.Join(temp, "X", "a.txt"), "a")
	dest := final

	seedJobs(t, m, 1000, &Job{
		ID: id, OwnerUID: 1000, Kind: KindExtract, State: StateRunning,
		Phase: phaseString(extract.PhaseLanding), Name: "pkg",
		Source: []string{filepath.Join(base, "pkg.zip")}, BaseDir: base,
		Dest: &dest, SmartExtract: true, LandingHasID: true,
		LandingDev: 1, LandingIno: 1, Order: 1, CreatedAt: time.Now().UTC(),
	})
	if err := m.recoverLocked(); err != nil {
		t.Fatal(err)
	}
	j := m.jobs[id]
	if j == nil || j.State != StateDone || j.Dest == nil {
		t.Fatalf("job = %+v", j)
	}
	if *j.Dest == final {
		t.Fatal("foreign target must not be treated as landed")
	}
	mustExist(t, filepath.Join(final, "foreign.txt"))
	mustExist(t, filepath.Join(*j.Dest, "a.txt"))
	mustNotExist(t, temp)
}

func TestWatchdogDoesNotStallProgressingJob(t *testing.T) {
	first := "/x/progress.zip"
	g := testGroup(first)
	started := make(chan struct{})
	stop := make(chan struct{})
	var once sync.Once
	svc := &fakeExtractor{
		groups: map[string]extract.Group{first: g},
		extract: func(ctx context.Context, req extract.Request) (extract.Result, error) {
			once.Do(func() { close(started) })
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					req.OnProgress(engine.Progress{Percent: 1})
				case <-stop:
					return extract.Result{Target: "/x/out", Files: 1}, nil
				case <-ctx.Done():
					return extract.Result{}, ctx.Err()
				}
			}
		},
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.stallTimeout = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	res, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil || len(res.Jobs) != 1 {
		t.Fatalf("submit: res=%+v err=%v", res, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
	time.Sleep(350 * time.Millisecond)
	j, err := m.Get(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateRunning {
		t.Fatalf("progressing job was stalled: %+v", j)
	}
	close(stop)
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
}

func TestStallDuringDeletingKeepsDone(t *testing.T) {
	first := "/x/delete-stall.zip"
	g := testGroup(first)
	started := make(chan struct{})
	var once sync.Once
	target := "/x/landed"
	svc := &fakeExtractor{
		groups: map[string]extract.Group{first: g},
		extract: func(ctx context.Context, req extract.Request) (extract.Result, error) {
			req.OnPhase(extract.PhaseDeleting)
			once.Do(func() { close(started) })
			<-ctx.Done()
			return extract.Result{Target: target, Files: 1}, ctx.Err()
		},
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.stallTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	res, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil || len(res.Jobs) != 1 {
		t.Fatalf("submit: res=%+v err=%v", res, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not start")
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	if j.Error != nil {
		t.Fatalf("error = %+v", j.Error)
	}
	if !hasWarning(j, extract.WarningSourceDeleteInterrupted) {
		t.Fatalf("warnings = %+v", j.Warnings)
	}
	if j.Dest == nil || *j.Dest != target {
		t.Fatalf("dest = %v, want %s", j.Dest, target)
	}
}

func TestWaitRunningPausesQueuedDispatch(t *testing.T) {
	first := "/x/a.zip"
	second := "/x/b.zip"
	gA := testGroup(first)
	gB := testGroup(second)
	started := make(chan string, 2)
	releaseA := make(chan struct{})
	svc := &fakeExtractor{
		groups: map[string]extract.Group{first: gA, second: gB},
		extract: func(ctx context.Context, req extract.Request) (extract.Result, error) {
			started <- req.Source
			if req.Source == first {
				select {
				case <-releaseA:
					return extract.Result{Target: "/x/a", Files: 1}, nil
				case <-ctx.Done():
					return extract.Result{}, ctx.Err()
				}
			}
			<-ctx.Done()
			return extract.Result{}, ctx.Err()
		},
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	defer m.Stop()

	for _, path := range []string{first, second} {
		res, err := m.Submit(ctx, 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: path}}})
		if err != nil || len(res.Jobs) != 1 {
			t.Fatalf("submit %s: res=%+v err=%v", path, res, err)
		}
	}
	select {
	case src := <-started:
		if src != first {
			t.Fatalf("first started = %s", src)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first job did not start")
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- m.WaitRunning(ctx) }()
	deadline := time.Now().Add(time.Second)
	for {
		m.mu.Lock()
		waiting := m.waiting
		m.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WaitRunning did not pause dispatch")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case src := <-started:
		t.Fatalf("queued job started during WaitRunning: %s", src)
	case <-time.After(150 * time.Millisecond):
	}

	close(releaseA)
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("WaitRunning: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("WaitRunning did not return")
	}
	select {
	case src := <-started:
		if src != second {
			t.Fatalf("next started = %s, want %s", src, second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued job did not resume after WaitRunning")
	}
}
