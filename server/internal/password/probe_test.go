package password

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/engine"
	"easyzip/internal/fingerprint"
	"easyzip/internal/store"
	"easyzip/internal/vault"
)

type call struct {
	kind     string
	password string
	entry    string
}

type fakeProber struct {
	mu        sync.Mutex
	calls     []call
	listErr   map[string]error
	testErr   map[string]error
	entries   []engine.Entry
	accept    string
	plain     bool
	delay     time.Duration
	active    int
	maxActive int
}

func (f *fakeProber) enter() {
	f.mu.Lock()
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
}

func (f *fakeProber) leave() {
	f.mu.Lock()
	f.active--
	f.mu.Unlock()
}

func (f *fakeProber) record(c call) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
}

func (f *fakeProber) List(ctx context.Context, req engine.ListRequest) (engine.ListResult, error) {
	f.enter()
	defer f.leave()
	f.record(call{kind: "list", password: req.Password})
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return engine.ListResult{}, ctx.Err()
		}
	}
	if err := f.listErr[req.Password]; err != nil {
		return engine.ListResult{}, err
	}
	entries := f.entries
	if entries == nil {
		entries = []engine.Entry{
			{Name: "big.bin", Size: 100, Encrypted: !f.plain},
			{Name: "a.txt", Size: 1, Encrypted: !f.plain},
			{Name: "dir", IsDir: true},
		}
	}
	return engine.ListResult{Entries: entries}, nil
}

func (f *fakeProber) Test(_ context.Context, req engine.TestRequest) error {
	f.enter()
	defer f.leave()
	entry := ""
	if len(req.Entries) > 0 {
		entry = req.Entries[0]
	}
	f.record(call{kind: "test", password: req.Password, entry: entry})
	if err := f.testErr[req.Password]; err != nil {
		return err
	}
	if req.Password != f.accept {
		return apperr.New(apperr.CodePasswordWrong, "密码不正确", "换一个密码")
	}
	return nil
}

func (f *fakeProber) callsOf(kind string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]call, 0, len(f.calls))
	for _, c := range f.calls {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

func setup(t *testing.T) (*Service, *store.Store, *vault.Service, string, *fakeProber) {
	t.Helper()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	v := vault.New(st)
	archive := filepath.Join(t.TempDir(), "a.7z")
	if err := os.WriteFile(archive, []byte("archive-bytes"), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	fake := &fakeProber{listErr: map[string]error{}, testErr: map[string]error{}}
	return New(st, v, fake), st, v, archive, fake
}

func mustEntry(t *testing.T, v *vault.Service, uid, name, password string) vault.Entry {
	t.Helper()
	e, err := v.Create(uid, vault.Entry{Name: name, Password: password}, false)
	if err != nil {
		t.Fatalf("vault.Create: %v", err)
	}
	return e
}

func TestCandidateOrderAndHit(t *testing.T) {
	svc, st, v, archive, fake := setup(t)
	uid := "1000"
	mustEntry(t, v, uid, "a", "pw1")
	b := mustEntry(t, v, uid, "b", "pw2")
	c := mustEntry(t, v, uid, "c", "pw3")

	fp, err := fingerprint.ContentFingerprint(archive)
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	if err := st.BindPassword(uid, fp, b.ID, time.Now().UTC()); err != nil {
		t.Fatalf("BindPassword: %v", err)
	}
	cAt := time.Now().UTC().Add(time.Minute)
	if err := v.Touch(uid, c.ID, cAt); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	fake.accept = "pw3"

	var progress []string
	res, err := svc.Try(context.Background(), Request{
		UID: uid, Archive: archive, Explicit: "explicit", Auto: true,
		Progress: func(tried, total int, cand Candidate) {
			progress = append(progress, cand.Password)
		},
	})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if res.Hit == nil || res.Hit.ID != c.ID || res.Hit.Source != "recent" || res.Tried != 3 {
		t.Fatalf("result = %+v", res)
	}
	want := []string{"explicit", "pw2", "pw3"}
	allLists := fake.callsOf("list")
	lists := make([]call, 0, len(allLists))
	for _, c := range allLists {
		if c.password != "" { // 跳过加密门禁的无密码列表
			lists = append(lists, c)
		}
	}
	if len(lists) != len(want) {
		t.Fatalf("list calls = %+v", lists)
	}
	for i, w := range want {
		if lists[i].password != w {
			t.Fatalf("list[%d] = %q, want %q", i, lists[i].password, w)
		}
	}
	if got := progress; len(got) != 3 || got[2] != "pw3" {
		t.Fatalf("progress = %v", got)
	}
	tests := fake.callsOf("test")
	if len(tests) == 0 || tests[len(tests)-1].entry != "a.txt" {
		t.Fatalf("single-entry test should use the smallest file: %+v", tests)
	}

	touched, ok, err := v.Get(uid, c.ID)
	if err != nil || !ok || touched.LastUsedAt == "" {
		t.Fatalf("hit should update lastUsedAt: %+v ok=%v err=%v", touched, ok, err)
	}
	meta, err := st.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta: %v", err)
	}
	binding, ok := meta.LookupPassword(fp)
	if !ok || binding.EntryID != c.ID {
		t.Fatalf("binding = %+v ok=%v", binding, ok)
	}
}

func TestAllFailedCountsEachEntry(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1001"
	mustEntry(t, v, uid, "a", "same-1")
	mustEntry(t, v, uid, "b", "same-2")
	fake.accept = "never"

	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if !res.AllFailed || res.Hit != nil || res.Tried != 2 {
		t.Fatalf("all-failed result = %+v, want two tried entries", res)
	}
}

func TestAutoOffUsesOnlyExplicit(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1002"
	mustEntry(t, v, uid, "a", "pw1")
	fake.accept = "pw1"

	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: false})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if !res.AllFailed || res.Tried != 0 {
		t.Fatalf("auto off result = %+v", res)
	}

	res, err = svc.Try(context.Background(), Request{UID: uid, Archive: archive, Explicit: "pw1", Auto: false})
	if err != nil {
		t.Fatalf("Try explicit: %v", err)
	}
	if res.Hit == nil || res.Hit.Source != "explicit" || res.Tried != 1 {
		t.Fatalf("explicit result = %+v", res)
	}
	used, ok, err := v.Get(uid, res.Hit.ID)
	if err != nil || !ok || used.LastUsedAt == "" || used.UseCount != 1 {
		t.Fatalf("explicit password matching vault entry should be marked used: %+v ok=%v err=%v", used, ok, err)
	}
}

func TestNonPasswordErrorAborts(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1003"
	mustEntry(t, v, uid, "a", "pw1")
	fake.listErr["pw1"] = apperr.New(apperr.CodeArchiveCorrupt, "压缩包损坏", "换包")
	fake.accept = "pw1"

	_, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeArchiveCorrupt {
		t.Fatalf("error = %v, want ARCHIVE_CORRUPT", err)
	}
	if len(fake.callsOf("test")) != 0 {
		t.Fatal("corrupt list must not trigger a single-entry test")
	}
}

func TestProbeRejectsCandidateWithoutFullTest(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1004"
	mustEntry(t, v, uid, "a", "pw1")
	mustEntry(t, v, uid, "b", "pw2")
	fake.listErr["pw1"] = apperr.New(apperr.CodePasswordWrong, "密码不正确", "换一个密码")
	fake.accept = "pw2"

	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if res.Hit == nil || res.Hit.Password != "pw2" || res.Tried != 2 {
		t.Fatalf("result = %+v", res)
	}
	for _, c := range fake.callsOf("test") {
		if c.password == "pw1" {
			t.Fatal("a candidate rejected by the probe must not run the single-entry test")
		}
	}
}

func TestTryIsGloballySerialized(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1005"
	mustEntry(t, v, uid, "a", "pw1")
	fake.accept = "pw1"
	fake.delay = 20 * time.Millisecond

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true}); err != nil {
				t.Errorf("Try: %v", err)
			}
		}()
	}
	wg.Wait()
	fake.mu.Lock()
	maxActive := fake.maxActive
	fake.mu.Unlock()
	if maxActive != 1 {
		t.Fatalf("max concurrent probes = %d, want 1", maxActive)
	}
}

func TestNotEncryptedSkipsVault(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1007"
	mustEntry(t, v, uid, "a", "pw1")
	fake.plain = true

	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if !res.NotEncrypted || res.Tried != 0 || res.Hit != nil {
		t.Fatalf("not-encrypted result = %+v", res)
	}
	if len(fake.callsOf("test")) != 0 {
		t.Fatal("not-encrypted archive must not run a password test")
	}
}

func TestNoFileEntryStillRunsSecondLevel(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1008"
	mustEntry(t, v, uid, "a", "pw1")
	fake.accept = "pw1"
	fake.entries = []engine.Entry{{Name: "dir", IsDir: true, Encrypted: true}}

	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true})
	if err != nil {
		t.Fatalf("Try: %v", err)
	}
	if res.Hit == nil {
		t.Fatalf("result = %+v, want hit", res)
	}
	tests := fake.callsOf("test")
	if len(tests) != 1 || tests[0].entry != "" {
		t.Fatalf("header probe without a file should still run a whole-archive test: %+v", tests)
	}
}

func TestContextCancellation(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1006"
	mustEntry(t, v, uid, "a", "pw1")
	fake.accept = "pw1"
	fake.delay = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Try(ctx, Request{UID: uid, Archive: archive, Explicit: "pw1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestCategoryFilterLimitsCandidates(t *testing.T) {
	svc, _, v, archive, fake := setup(t)
	uid := "1103"
	if _, err := v.Create(uid, vault.Entry{Name: "a", Password: "pw-a", Tags: []string{"常用"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Create(uid, vault.Entry{Name: "b", Password: "pw-b", Tags: []string{"工作"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Create(uid, vault.Entry{Name: "c", Password: "pw-c"}, false); err != nil {
		t.Fatal(err)
	}

	fake.accept = "pw-c"
	res, err := svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true, Categories: []string{"default"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hit == nil || res.Hit.Password != "pw-c" || res.Tried != 1 {
		t.Fatalf("default filter result = %+v", res)
	}

	fake.accept = "pw-b"
	res, err = svc.Try(context.Background(), Request{UID: uid, Archive: archive, Auto: true, Categories: []string{"常用", "工作"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hit == nil || res.Hit.Password != "pw-b" || res.Tried != 2 {
		t.Fatalf("multi-category result = %+v", res)
	}
}
