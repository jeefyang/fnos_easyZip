package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/engine"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
)

type fakeEngine struct {
	mu          sync.Mutex
	listRes     engine.ListResult
	listErr     error
	extractErr  error
	extract     func(context.Context, engine.ExtractRequest) error
	listCalls   int
	listReqs    []engine.ListRequest
	extractReqs []engine.ExtractRequest
}

func (f *fakeEngine) List(_ context.Context, req engine.ListRequest) (engine.ListResult, error) {
	f.mu.Lock()
	f.listCalls++
	f.listReqs = append(f.listReqs, req)
	f.mu.Unlock()
	if f.listErr != nil {
		return engine.ListResult{}, f.listErr
	}
	if f.listRes.Entries == nil {
		return engine.ListResult{Entries: []engine.Entry{{Name: "a.txt", Size: 4}}}, nil
	}
	return f.listRes, nil
}

func (f *fakeEngine) Extract(ctx context.Context, req engine.ExtractRequest, onProgress func(engine.Progress)) error {
	f.mu.Lock()
	f.extractReqs = append(f.extractReqs, req)
	f.mu.Unlock()
	if f.extract != nil {
		return f.extract(ctx, req)
	}
	return f.extractErr
}

func (f *fakeEngine) lastExtract(t *testing.T) engine.ExtractRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.extractReqs) == 0 {
		t.Fatal("engine.Extract was not called")
	}
	return f.extractReqs[len(f.extractReqs)-1]
}

func (f *fakeEngine) lists() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls
}

type aclChecker struct {
	deletable bool
}

func (c aclChecker) CheckUserACL(_ context.Context, _ int, ps []string) ([]platform.ACL, error) {
	out := make([]platform.ACL, 0, len(ps))
	for _, p := range ps {
		out = append(out, platform.ACL{Path: p, Readable: true, Writable: true, Deletable: c.deletable})
	}
	return out, nil
}

func newTestService(t *testing.T, deletable bool) (*Service, *fakeEngine, string) {
	t.Helper()
	root := realPath(t, t.TempDir())
	fake := &fakeEngine{}
	access := authz.New(paths.NewGuard([]string{root}), aclChecker{deletable: deletable})
	svc := New(fake, access)
	svc.FreeBytes = func(string) (uint64, error) { return 1 << 62, nil }
	return svc, fake, root
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", path, err)
	}
	return real
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", path, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

func touchSource(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		writeFiles(t, root, map[string]string{name: "x"})
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist (err=%v)", path, err)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

func noExtractTemps(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".easyzip-tmp-") {
			t.Fatalf("leftover temp dir: %s", entry.Name())
		}
	}
}

func TestAnalyzeGroupAndPackageName(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "a.7z.001", "a.7z.002", "a.7z.003")

	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "a.7z.002"))
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if g.First != filepath.Join(root, "a.7z.001") {
		t.Fatalf("first = %s", g.First)
	}
	if len(g.Members) != 3 || g.Total != 3 || len(g.Missing) != 0 {
		t.Fatalf("group = %+v", g)
	}
	if g.PackageName != "a" || !g.IsVolume || !g.DeleteAllowed || len(g.Snapshots) != 3 {
		t.Fatalf("group metadata = %+v", g)
	}
}

func TestAnalyzeMissingFirst(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "a.7z.002")

	_, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "a.7z.002"))
	assertCode(t, err, apperr.CodeMissingVolume)
	if !strings.Contains(err.Error(), "a.7z.001") {
		t.Fatalf("error should name the missing first volume: %v", err)
	}
}

func TestAnalyzeMissingMiddleAllowed(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "a.7z.001", "a.7z.003")

	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "a.7z.001"))
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if g.Total != 3 || len(g.Missing) != 1 || filepath.Base(g.Missing[0]) != "a.7z.002" {
		t.Fatalf("missing middle not recorded: %+v", g)
	}
}

func TestAnalyzeZipHeadFromTail(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "data.zip", "data.z01", "data.z02")

	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "data.z02"))
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if g.First != filepath.Join(root, "data.zip") || len(g.Members) != 3 || g.PackageName != "data" {
		t.Fatalf("zip head group = %+v", g)
	}
}

func TestAnalyzeRarTailAndPartPadding(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "old.rar", "old.r00", "old.r01")
	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "old.r01"))
	if err != nil {
		t.Fatalf("Analyze rar: %v", err)
	}
	if g.First != filepath.Join(root, "old.rar") || len(g.Members) != 3 || g.PackageName != "old" {
		t.Fatalf("rar group = %+v", g)
	}

	dir := realPath(t, t.TempDir())
	touchSource(t, dir, "p.part01.rar", "p.part02.rar", "p.part03.rar")
	access := authz.New(paths.NewGuard([]string{dir}), aclChecker{deletable: true})
	partSvc := New(&fakeEngine{}, access)
	partSvc.FreeBytes = func(string) (uint64, error) { return 1 << 62, nil }
	g, err = partSvc.Analyze(context.Background(), 1000, filepath.Join(dir, "p.part02.rar"))
	if err != nil {
		t.Fatalf("Analyze part: %v", err)
	}
	if g.First != filepath.Join(dir, "p.part01.rar") || len(g.Members) != 3 || g.Total != 3 {
		t.Fatalf("part group = %+v", g)
	}
}

func TestAnalyzeRejectsZeroSizeAndDirectory(t *testing.T) {
	svc, _, root := newTestService(t, true)
	writeFiles(t, root, map[string]string{"empty.zip": ""})
	_, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "empty.zip"))
	assertCode(t, err, apperr.CodeInvalidRequest)

	if err := os.Mkdir(filepath.Join(root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Analyze(context.Background(), 1000, filepath.Join(root, "folder"))
	assertCode(t, err, apperr.CodeInvalidRequest)
}

func TestSmartSingleRootAndJunk(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{
			"X/a.txt":       "hello",
			"__MACOSX/junk": "junk",
			".DS_Store":     "junk",
			"X/sub/b.txt":   "world",
		})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	want := filepath.Join(root, "X")
	if res.Target != want || !res.SingleRoot || res.PackageName != "pkg" || res.Files != 2 {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustExist(t, filepath.Join(want, "sub", "b.txt"))
	mustNotExist(t, filepath.Join(want, "__MACOSX"))
	noExtractTemps(t, root)
}

func TestNonSingleRootFallsBackToPackageDir(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"a.txt": "a", "b/b.txt": "b"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	want := filepath.Join(root, "pkg")
	if res.Target != want || res.SingleRoot {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustExist(t, filepath.Join(want, "b", "b.txt"))
}

func TestSingleFileGetsPackageDir(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "pkg") || res.Files != 1 {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, filepath.Join(root, "pkg", "a.txt"))
}

func TestSmartOffKeepsRoot(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"), DisableSmart: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "pkg") || res.Smart {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, filepath.Join(root, "pkg", "X", "a.txt"))
}

func TestTargetCollisionAddsSuffix(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	writeFiles(t, root, map[string]string{"X/old.txt": "old", "X (2)/old2.txt": "old"})
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	want := filepath.Join(root, "X (3)")
	if res.Target != want {
		t.Fatalf("target = %s, want %s", res.Target, want)
	}
	mustExist(t, filepath.Join(want, "a.txt"))
	mustExist(t, filepath.Join(root, "X", "old.txt"))
}

func TestEmptyArchiveFailsAndCleansTemp(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{".DS_Store": "junk", "._x": "junk"})
		return nil
	}

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	assertCode(t, err, apperr.CodeArchiveCorrupt)
	noExtractTemps(t, root)
	mustNotExist(t, filepath.Join(root, "pkg"))
}

func TestDirectoriesOnlyLandsButKeepsSource(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	source := filepath.Join(root, "pkg.zip")
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/empty/": ""})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: source, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Files != 0 || res.Target != filepath.Join(root, "X") {
		t.Fatalf("result = %+v", res)
	}
	if !hasWarning(res.Warnings, "SOURCE_KEPT_NO_FILES") {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	mustExist(t, source)
}

func TestDeleteSourceRemovesWholeVolumeGroupOnly(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "v.7z.001", "v.7z.002", "v.7z.003", "v.par2")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "v.7z.002"), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(res.Deleted) != 3 {
		t.Fatalf("deleted = %v", res.Deleted)
	}
	for _, name := range []string{"v.7z.001", "v.7z.002", "v.7z.003"} {
		mustNotExist(t, filepath.Join(root, name))
	}
	mustExist(t, filepath.Join(root, "v.par2"))
}

func TestDeleteSourceSkipsChangedMember(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "m.7z.001", "m.7z.002")
	first := filepath.Join(root, "m.7z.001")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		f, err := os.OpenFile(req.Archive, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = f.WriteString("changed")
		_ = f.Close()
		return err
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: first, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	mustExist(t, first)
	mustNotExist(t, filepath.Join(root, "m.7z.002"))
	if !hasWarning(res.Warnings, "SOURCE_DELETE_SKIPPED") {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
}

func TestDeleteDeniedKeepsSources(t *testing.T) {
	svc, fake, root := newTestService(t, false)
	touchSource(t, root, "pkg.zip")
	source := filepath.Join(root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: source, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !hasWarning(res.Warnings, "SOURCE_DELETE_DENIED") || len(res.Deleted) != 0 {
		t.Fatalf("result = %+v", res)
	}
	mustExist(t, source)
}

func TestEngineFailureCleansTemp(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extractErr = apperr.New(apperr.CodeArchiveCorrupt, "压缩包损坏", "换包")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	assertCode(t, err, apperr.CodeArchiveCorrupt)
	noExtractTemps(t, root)
	mustExist(t, filepath.Join(root, "pkg.zip"))
}

func TestCancelCleansTemp(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extractErr = apperr.New(apperr.CodeJobCancelled, "任务已取消", "重新入队即可")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	assertCode(t, err, apperr.CodeJobCancelled)
	noExtractTemps(t, root)
	mustExist(t, filepath.Join(root, "pkg.zip"))
}

func TestPrecheckDiskFullStopsBeforeTemp(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.listRes = engine.ListResult{Entries: []engine.Entry{{Name: "a.txt", Size: 1000}}}
	svc.FreeBytes = func(string) (uint64, error) { return 100, nil }

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	assertCode(t, err, apperr.CodeDiskFull)
	noExtractTemps(t, root)
	if len(fake.extractReqs) != 0 {
		t.Fatal("engine must not run when precheck fails")
	}
}

func TestPrecheckSkippedForTarGz(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "t.tgz")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"a.txt": "a"})
		return nil
	}
	svc.FreeBytes = func(string) (uint64, error) { return 0, nil }

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "t.tgz"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if fake.lists() != 0 {
		t.Fatalf("tar.gz must skip precheck, list calls = %d", fake.lists())
	}
	if res.Target != filepath.Join(root, "t") {
		t.Fatalf("target = %s", res.Target)
	}
}

func TestPhasesAndProgress(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}
	var phases []Phase
	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
		OnPhase: func(p Phase) { phases = append(phases, p) },
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	want := []Phase{PhaseExtracting, PhaseExtracted, PhaseLanding, PhaseLanded}
	if len(phases) != len(want) {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	for i := range want {
		if phases[i] != want[i] {
			t.Fatalf("phases = %v, want %v", phases, want)
		}
	}
	if res.Target == "" {
		t.Fatal("target empty")
	}
}

func TestGeneratedJobIDAndTempName(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		if !strings.Contains(filepath.Base(req.Dest), ".easyzip-tmp-") {
			return errors.New("bad temp dir: " + req.Dest)
		}
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}
	res, err := svc.Extract(context.Background(), Request{
		UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.JobID == "" || len(res.JobID) != 16 {
		t.Fatalf("job id = %q", res.JobID)
	}
	if _, err := svc.Extract(context.Background(), Request{
		JobID: "../bad", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	}); err == nil {
		t.Fatal("invalid job id must be rejected")
	}
}

func TestOnlyOwnTempIsRemoved(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.zip")
	writeFiles(t, root, map[string]string{
		".easyzip-tmp-other/keep.txt": "keep",
		".easyzip-tmp-job1/stale.txt": "stale",
	})
	fake.extractErr = apperr.New(apperr.CodeArchiveCorrupt, "压缩包损坏", "换包")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.zip"),
	})
	assertCode(t, err, apperr.CodeArchiveCorrupt)
	mustNotExist(t, filepath.Join(root, ".easyzip-tmp-job1"))
	mustExist(t, filepath.Join(root, ".easyzip-tmp-other", "keep.txt"))
}

func TestOpensFirstVolumeNotSelectedTail(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "v.7z.001", "v.7z.002")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "v.7z.002"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	req := fake.lastExtract(t)
	if req.Archive != filepath.Join(root, "v.7z.001") {
		t.Fatalf("archive = %s", req.Archive)
	}
}

func TestEncryptedFlagAndPassword(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "enc.7z")
	fake.listRes = engine.ListResult{Entries: []engine.Entry{{Name: "a.txt", Size: 4, Encrypted: true}}}
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "enc.7z"), Password: "pw",
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	req := fake.lastExtract(t)
	if !req.Encrypted || req.Password != "pw" {
		t.Fatalf("extract request = %+v", req)
	}
	if len(fake.listReqs) != 1 || fake.listReqs[0].Password != "pw" {
		t.Fatalf("list requests = %+v", fake.listReqs)
	}
}

func TestListErrorStopsBeforeTemp(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "enc.7z")
	fake.listErr = apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "enc.7z"),
	})
	assertCode(t, err, apperr.CodePasswordRequired)
	noExtractTemps(t, root)
	if len(fake.extractReqs) != 0 {
		t.Fatal("engine must not run when list fails")
	}
}

func TestMissingMiddleNamesGapOnFailure(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "g.7z.001", "g.7z.003")
	fake.extractErr = apperr.New(apperr.CodeMissingVolume, "缺少分卷或包已损坏", "补齐全部分卷后重试")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "g.7z.001"),
	})
	assertCode(t, err, apperr.CodeMissingVolume)
	if !strings.Contains(err.Error(), "g.7z.002") || !strings.Contains(err.Error(), "3 卷") {
		t.Fatalf("error should name the gap: %v", err)
	}
}

func TestDestDirReplacesBase(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	writeFiles(t, root, map[string]string{"src/pkg.zip": "x"})
	if err := os.Mkdir(filepath.Join(root, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "src", "pkg.zip"),
		DestDir: filepath.Join(root, "out"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "out", "X") {
		t.Fatalf("target = %s", res.Target)
	}
}

func TestRequiredSpace(t *testing.T) {
	const mb = int64(1 << 20)
	if got := requiredSpace(0); got != 256*mb {
		t.Fatalf("requiredSpace(0) = %d", got)
	}
	if got := requiredSpace(1 * mb); got != 257*mb {
		t.Fatalf("requiredSpace(1MB) = %d", got)
	}
	if got := requiredSpace(4 * 1024 * mb); got != 4*1024*mb+256*mb {
		t.Fatalf("requiredSpace(4GB) = %d", got)
	}
	if got := satAdd(1, 2); got != 3 {
		t.Fatalf("satAdd = %d", got)
	}
}

func hasWarning(warnings []Warning, code string) bool {
	for _, warning := range warnings {
		if warning.Code == code {
			return true
		}
	}
	return false
}

func assertCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("error = %T %v, want %s", err, err, code)
	}
	if ae.Code != code {
		t.Fatalf("code = %s, want %s (%v)", ae.Code, code, err)
	}
}

func TestDeleteUsesEnqueueSnapshot(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "m.7z.001", "m.7z.002")
	first := filepath.Join(root, "m.7z.001")
	g, err := svc.Analyze(context.Background(), 1000, first)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	// 入队后、开跑前源文件被改动：删源必须按入队快照跳过它。
	if err := os.WriteFile(first, []byte("changed-after-enqueue"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"X/a.txt": "a"})
		return nil
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Group: &g, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	mustExist(t, first)
	mustNotExist(t, filepath.Join(root, "m.7z.002"))
	if !hasWarning(res.Warnings, "SOURCE_DELETE_SKIPPED") {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
}

func TestDeleteSourceReusableAndIncomplete(t *testing.T) {
	svc, _, root := newTestService(t, true)
	source := filepath.Join(root, "a.zip")
	touchSource(t, root, "a.zip")
	g, err := svc.Analyze(context.Background(), 1000, source)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}

	incomplete := g
	incomplete.Snapshots = nil
	deleted, warnings, err := svc.DeleteSource(context.Background(), 1000, incomplete)
	if err != nil || len(deleted) != 0 || !hasWarning(warnings, WarningSourceDeleteIncomplete) {
		t.Fatalf("incomplete result = %v %v %v", deleted, warnings, err)
	}
	mustExist(t, source)

	deleted, warnings, err = svc.DeleteSource(context.Background(), 1000, g)
	if err != nil || len(warnings) != 0 || len(deleted) != 1 {
		t.Fatalf("retry result = %v %v %v", deleted, warnings, err)
	}
	mustNotExist(t, source)
}

func TestDeleteSourceTreatsMissingMemberAsDone(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "m.7z.001", "m.7z.002")
	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "m.7z.001"))
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "m.7z.001")); err != nil {
		t.Fatal(err)
	}

	deleted, warnings, err := svc.DeleteSource(context.Background(), 1000, g)
	if err != nil || len(warnings) != 0 || len(deleted) != 1 {
		t.Fatalf("retry after partial delete = %v %v %v", deleted, warnings, err)
	}
	mustNotExist(t, filepath.Join(root, "m.7z.002"))
}

func TestDeleteSourceRejectsSnapshotOutsideGroup(t *testing.T) {
	svc, _, root := newTestService(t, true)
	touchSource(t, root, "a.zip", "other.zip")
	g, err := svc.Analyze(context.Background(), 1000, filepath.Join(root, "a.zip"))
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	g.Snapshots[0].Path = filepath.Join(root, "other.zip")

	deleted, warnings, err := svc.DeleteSource(context.Background(), 1000, g)
	if err != nil || len(deleted) != 0 || !hasWarning(warnings, WarningSourceDeleteIncomplete) {
		t.Fatalf("mismatched snapshot = %v %v %v", deleted, warnings, err)
	}
	mustExist(t, filepath.Join(root, "a.zip"))
	mustExist(t, filepath.Join(root, "other.zip"))
}

func TestMissingMiddleGapOnCorruptFailure(t *testing.T) {
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "g.7z.001", "g.7z.003")
	fake.extractErr = apperr.New(apperr.CodeArchiveCorrupt, "压缩包损坏或格式不支持", "确认文件完整")

	_, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "g.7z.001"),
	})
	assertCode(t, err, apperr.CodeArchiveCorrupt)
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("error type = %T", err)
	}
	if !strings.Contains(ae.Message, "本地编号缺") || !strings.Contains(ae.Message, "g.7z.002") {
		t.Fatalf("message should name the gap: %q", ae.Message)
	}
}

// "测试文件.txt" 的 GBK 字节（模拟 7-Zip 在 Linux 上按原始字节落盘）。
var gbkRawName = string([]byte{0xB2, 0xE2, 0xCA, 0xD4, 0xCE, 0xC4, 0xBC, 0xFE, '.', 't', 'x', 't'})

func TestEncodingAutoFixRenamesBeforeLanding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.7z")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"d/": "", gbkRawName: "x"})
		return nil
	}
	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.7z"),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Encoding != "gb18030" || !res.EncodingAutoFix || res.EncodingFixed != 1 {
		t.Fatalf("encoding result = %+v", res)
	}
	mustExist(t, filepath.Join(res.Target, "测试文件.txt"))
	mustNotExist(t, filepath.Join(res.Target, gbkRawName))
	noExtractTemps(t, root)
}

func TestEncodingManualUTF8KeepsRawNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	svc, fake, root := newTestService(t, true)
	touchSource(t, root, "pkg.7z")
	fake.extract = func(_ context.Context, req engine.ExtractRequest) error {
		writeFiles(t, req.Dest, map[string]string{"d/": "", gbkRawName: "x"})
		return nil
	}
	res, err := svc.Extract(context.Background(), Request{
		JobID: "job1", UID: 1000, Source: filepath.Join(root, "pkg.7z"), Encoding: "utf-8",
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.EncodingFixed != 0 {
		t.Fatalf("manual utf-8 should not rename: %+v", res)
	}
	mustExist(t, filepath.Join(res.Target, gbkRawName))
}
