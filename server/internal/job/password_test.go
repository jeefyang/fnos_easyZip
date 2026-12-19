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
	"easyzip/internal/extract"
	"easyzip/internal/password"
)

type fakeTrier struct {
	mu    sync.Mutex
	calls int
	fn    func(context.Context, password.Request) (password.Result, error)
}

func (f *fakeTrier) Try(ctx context.Context, req password.Request) (password.Result, error) {
	f.mu.Lock()
	f.calls++
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return password.Result{AllFailed: true}, nil
	}
	return fn(ctx, req)
}

func (f *fakeTrier) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func passwordHint(p string) *string { return &p }

type fakeUsage struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeUsage) TouchPassword(uid, password string, at time.Time) error {
	f.mu.Lock()
	f.calls = append(f.calls, uid+":"+password)
	f.mu.Unlock()
	return nil
}

func (f *fakeUsage) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func TestExplicitPasswordSuccessRecordsVaultUsage(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	usage := &fakeUsage{}
	m.SetPasswordUsage(usage)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{Password: passwordHint("explicit-pw"), TryVault: func() *bool { v := false; return &v }()},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	if usage.count() != 1 || usage.calls[0] != "1000:explicit-pw" {
		t.Fatalf("usage calls = %+v, want one explicit-pw record", usage.calls)
	}
}

func TestTryVaultHitDoesNotDoubleCountUsage(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		return password.Result{Hit: &password.Candidate{ID: "e1", Name: "a", Password: "hit-pw", Source: password.SourceVault}, Tried: 1}, nil
	}})
	usage := &fakeUsage{}
	m.SetPasswordUsage(usage)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	// password.Service.Try 已经在命中时记过使用，任务成功时不得再记一次。
	if usage.count() != 0 {
		t.Fatalf("usage calls = %+v, want none for probe hit", usage.calls)
	}
}

func TestProbeDeniedReadFailsWithoutProbing(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	m := newTestManager(t, svc, allowChecker{}, 1)
	var probes int32
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		atomic.AddInt32(&probes, 1)
		return password.Result{AllFailed: true}, nil
	}})
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	// Submit 期间的授权已通过；模拟恢复后旧授权失效，试库前必须重新判定。
	m.access = denyReadChecker{deny: first}
	m.Start(context.Background())
	defer m.Stop()

	j := waitState(t, m, 1000, res.Jobs[0].ID, StateFailed)
	if j.Error == nil || j.Error.Code != string(apperr.CodeACLDenied) {
		t.Fatalf("error = %+v, want ACL_DENIED", j.Error)
	}
	if got := atomic.LoadInt32(&probes); got != 0 {
		t.Fatalf("probe calls = %d, want 0", got)
	}
}

func TestProbeSkippedForFormatsWithoutEncryption(t *testing.T) {
	first := "/x/a.tar.gz"
	seen := make(chan string, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Password
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	var probes int32
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		atomic.AddInt32(&probes, 1)
		return password.Result{AllFailed: true}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	if got := atomic.LoadInt32(&probes); got != 0 {
		t.Fatalf("probe calls = %d, want 0", got)
	}
	select {
	case got := <-seen:
		if got != "" {
			t.Fatalf("extract password = %q, want empty", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}
}

func TestNotEncryptedKeepsExplicitPassword(t *testing.T) {
	first := "/x/a.7z"
	seen := make(chan string, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Password
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		return password.Result{NotEncrypted: true}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{Password: passwordHint("pw")},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		if got != "pw" {
			t.Fatalf("extract password = %q, want pw", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}
}

func TestTryVaultHitUsesPasswordForExtraction(t *testing.T) {
	first := "/x/a.7z"
	seen := make(chan string, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Password
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(_ context.Context, req password.Request) (password.Result, error) {
		if req.Archive != first {
			t.Errorf("archive = %q, want %q", req.Archive, first)
		}
		if req.Explicit != "" {
			t.Errorf("explicit = %q, want empty", req.Explicit)
		}
		return password.Result{
			Hit:   &password.Candidate{ID: "v1", Name: "条目", Password: "secret", Source: password.SourceVault},
			Tried: 2,
		}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		if got != "secret" {
			t.Fatalf("extract password = %q, want secret", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}
	if j.PasswordTried != 2 {
		t.Fatalf("passwordTried = %d, want 2", j.PasswordTried)
	}
}

func TestTryVaultAllFailedWaitsPassword(t *testing.T) {
	first := "/x/a.7z"
	var extracts int32
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(context.Context, extract.Request) (extract.Result, error) {
		atomic.AddInt32(&extracts, 1)
		return extract.Result{}, errors.New("不应开始解压")
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		return password.Result{AllFailed: true, Tried: 3}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateWaitingPassword)
	if j.PasswordTried != 3 {
		t.Fatalf("passwordTried = %d, want 3", j.PasswordTried)
	}
	if j.PasswordConflict {
		t.Fatal("all candidates failed is not a password/data conflict")
	}
	if got := atomic.LoadInt32(&extracts); got != 0 {
		t.Fatalf("extract calls = %d, want 0", got)
	}
}

func TestTryVaultNotEncryptedExtractsWithoutPassword(t *testing.T) {
	first := "/x/a.7z"
	seen := make(chan string, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		seen <- req.Password
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		return password.Result{NotEncrypted: true}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateDone)
	select {
	case got := <-seen:
		if got != "" {
			t.Fatalf("extract password = %q, want empty", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extraction not started")
	}
}

func TestProbeDoesNotOccupyExtractionSlot(t *testing.T) {
	firstA := "/x/a.7z"
	firstB := "/x/b.7z"
	probeStarted := make(chan struct{}, 1)
	releaseProbe := make(chan struct{})
	bStarted := make(chan struct{}, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{
		firstA: testGroup(firstA),
		firstB: testGroup(firstB),
	}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		if req.Source == firstB {
			bStarted <- struct{}{}
		}
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(ctx context.Context, req password.Request) (password.Result, error) {
		probeStarted <- struct{}{}
		select {
		case <-releaseProbe:
		case <-ctx.Done():
			return password.Result{}, ctx.Err()
		}
		return password.Result{
			Hit:   &password.Candidate{ID: "v1", Name: "条目", Password: "pw", Source: password.SourceVault},
			Tried: 1,
		}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()

	ra, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: firstA}}})
	if err != nil {
		t.Fatal(err)
	}
	rb, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:  "extract",
		Items: []Item{{Path: firstB, Options: &Options{TryVault: boolPtr(false)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-probeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("probe not started")
	}
	// 试库不占槽，任务在试库期间仍应是 queued（SPEC §8.3）。
	if j, err := m.Get(1000, ra.Jobs[0].ID, false); err != nil {
		t.Fatal(err)
	} else if j.State != StateQueued {
		t.Fatalf("state during probe = %s, want queued", j.State)
	}
	// 试库不占解压槽，B 应在 A 仍处于试库时开始解压。
	select {
	case <-bStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("extraction slot blocked by probing")
	}
	close(releaseProbe)
	waitState(t, m, 1000, rb.Jobs[0].ID, StateDone)
	waitState(t, m, 1000, ra.Jobs[0].ID, StateDone)
}

func TestSetPasswordResumesWaitingJob(t *testing.T) {
	first := "/x/a.7z"
	var calls int32
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return extract.Result{}, apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码")
		}
		if req.Password != "pw" {
			return extract.Result{}, apperr.New(apperr.CodePasswordWrong, "密码不正确", "换一个密码")
		}
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{TryVault: boolPtr(false)},
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting := waitState(t, m, 1000, res.Jobs[0].ID, StateWaitingPassword)
	temp, err := extract.TempDir(waiting.BaseDir, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}

	updated, err := m.SetPassword(1000, []string{waiting.ID}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated) != 1 || updated[0].State != StateQueued {
		t.Fatalf("updated = %+v", updated)
	}
	if updated[0].Order != waiting.Order {
		t.Fatalf("order = %d, want %d", updated[0].Order, waiting.Order)
	}
	if updated[0].PasswordTried != 0 {
		t.Fatalf("passwordTried = %d, want 0", updated[0].PasswordTried)
	}
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp dir still exists: %v", err)
	}
	waitState(t, m, 1000, waiting.ID, StateDone)
}

func TestSetPasswordValidatesBeforeUsingSlot(t *testing.T) {
	first := "/x/a.7z"
	var extracts int32
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(_ context.Context, req extract.Request) (extract.Result, error) {
		if atomic.AddInt32(&extracts, 1) == 1 {
			return extract.Result{}, apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码")
		}
		return extract.Result{JobID: req.JobID, Target: filepath.Join(req.DestDir, "out"), Files: 1}, nil
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{TryVault: boolPtr(false)},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Jobs[0].ID
	waitState(t, m, 1000, id, StateWaitingPassword)

	probed := make(chan password.Request, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(_ context.Context, req password.Request) (password.Result, error) {
		probed <- req
		return password.Result{AllFailed: true, Tried: 1}, nil
	}})
	if _, err := m.SetPassword(1000, []string{id}, "bad"); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-probed:
		if req.Auto {
			t.Fatal("补密码且关闭自动试库时不应扫描密码库")
		}
		if req.Explicit != "bad" {
			t.Fatalf("explicit = %q, want bad", req.Explicit)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("password was not validated")
	}
	j := waitState(t, m, 1000, id, StateWaitingPassword)
	if j.PasswordTried != 1 {
		t.Fatalf("passwordTried = %d, want 1", j.PasswordTried)
	}
	if got := atomic.LoadInt32(&extracts); got != 1 {
		t.Fatalf("extract calls = %d, want only the first failed attempt", got)
	}
}

func TestSetPasswordRejectsOtherUser(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(context.Context, extract.Request) (extract.Result, error) {
		return extract.Result{}, apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码")
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{TryVault: boolPtr(false)},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, 1000, res.Jobs[0].ID, StateWaitingPassword)

	_, err = m.SetPassword(2000, []string{res.Jobs[0].ID}, "pw")
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeJobNotFound {
		t.Fatalf("err = %v, want JOB_NOT_FOUND", err)
	}
}

func TestCancelDuringProbe(t *testing.T) {
	first := "/x/a.7z"
	probeStarted := make(chan struct{}, 1)
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(ctx context.Context, _ password.Request) (password.Result, error) {
		probeStarted <- struct{}{}
		<-ctx.Done()
		return password.Result{}, ctx.Err()
	}})
	m.Start(context.Background())
	defer m.Stop()

	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-probeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("probe not started")
	}
	j, err := m.Cancel(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelled {
		t.Fatalf("state = %s, want cancelled", j.State)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		m.mu.Lock()
		busy := len(m.probing) > 0
		m.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe did not exit")
		}
		time.Sleep(5 * time.Millisecond)
	}
	j, err = m.Get(1000, res.Jobs[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != StateCancelled {
		t.Fatalf("state after probe exit = %s, want cancelled", j.State)
	}
}

func TestWrongExplicitWithoutVaultCountsOnce(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(context.Context, extract.Request) (extract.Result, error) {
		return extract.Result{}, apperr.New(apperr.CodePasswordWrong, "密码不正确", "换一个密码")
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{
		Kind:     "extract",
		Items:    []Item{{Path: first}},
		Defaults: Defaults{TryVault: boolPtr(false), Password: passwordHint("bad")},
	})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateWaitingPassword)
	if j.PasswordTried != 1 {
		t.Fatalf("passwordTried = %d, want 1", j.PasswordTried)
	}
}

func TestVerifiedPasswordFailureDoesNotDoubleCount(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	svc.extract = func(context.Context, extract.Request) (extract.Result, error) {
		// 探针命中后整套解压仍报密码错：可能是密码与数据错误叠加（SPEC §6.4）。
		return extract.Result{}, apperr.New(apperr.CodePasswordWrong, "密码或数据错误", "换密码再试")
	}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.SetPasswordTrier(&fakeTrier{fn: func(context.Context, password.Request) (password.Result, error) {
		return password.Result{
			Hit:   &password.Candidate{ID: "v1", Name: "条目", Password: "pw", Source: password.SourceVault},
			Tried: 2,
		}, nil
	}})
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateWaitingPassword)
	if j.PasswordTried != 2 {
		t.Fatalf("passwordTried = %d, want 2", j.PasswordTried)
	}
	if !j.PasswordConflict {
		t.Fatal("verified password plus extraction password error should mark passwordConflict")
	}
}

func TestProbeStalledFailsJob(t *testing.T) {
	first := "/x/a.7z"
	svc := &fakeExtractor{groups: map[string]extract.Group{first: testGroup(first)}}
	m := newTestManager(t, svc, allowChecker{}, 1)
	m.stallTimeout = 100 * time.Millisecond
	m.SetPasswordTrier(&fakeTrier{fn: func(ctx context.Context, _ password.Request) (password.Result, error) {
		<-ctx.Done()
		return password.Result{}, ctx.Err()
	}})
	m.Start(context.Background())
	defer m.Stop()
	res, err := m.Submit(context.Background(), 1000, SubmitRequest{Kind: "extract", Items: []Item{{Path: first}}})
	if err != nil {
		t.Fatal(err)
	}
	j := waitState(t, m, 1000, res.Jobs[0].ID, StateFailed)
	if j.Error == nil || j.Error.Code != string(apperr.CodeStalled) {
		t.Fatalf("error = %+v, want STALLED", j.Error)
	}
}
