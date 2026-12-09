package compress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/engine"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
)

type fakeEngine struct {
	compress func(context.Context, engine.CompressRequest) error
	testErr  error
	tests    []engine.TestRequest
}

func (f *fakeEngine) Compress(ctx context.Context, req engine.CompressRequest, _ func(engine.Progress)) error {
	if f.compress != nil {
		return f.compress(ctx, req)
	}
	return os.WriteFile(req.Dest, []byte("archive"), 0o600)
}

func (f *fakeEngine) Test(_ context.Context, req engine.TestRequest) error {
	f.tests = append(f.tests, req)
	return f.testErr
}

type aclChecker struct{ allow bool }

func (c aclChecker) CheckUserACL(_ context.Context, _ int, ps []string) ([]platform.ACL, error) {
	out := make([]platform.ACL, 0, len(ps))
	for _, p := range ps {
		out = append(out, platform.ACL{Path: p, Readable: c.allow, Writable: c.allow, Deletable: c.allow})
	}
	return out, nil
}

func newTestService(t *testing.T, allow bool) (*Service, *fakeEngine, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{}
	access := authz.New(paths.NewGuard([]string{root}), aclChecker{allow: allow})
	return New(eng, access), eng, root
}

func TestCompressRenamesPartAndDedupes(t *testing.T) {
	svc, _, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "out.7z")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var part string
	res, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: dest, Format: "7z",
		OnPrepare: func(p string) { part = p },
	})
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if res.Dest != filepath.Join(root, "out (2).7z") {
		t.Fatalf("dest = %q", res.Dest)
	}
	if part != filepath.Join(root, "out (2).7z.easyzip-part") {
		t.Fatalf("part = %q", part)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part should be renamed away: %v", err)
	}
	b, err := os.ReadFile(res.Dest)
	if err != nil || string(b) != "archive" {
		t.Fatalf("content = %q err=%v", b, err)
	}
}

func TestCompressRemovesPartOnFailure(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.compress = func(_ context.Context, req engine.CompressRequest) error {
		if err := os.WriteFile(req.Dest, []byte("partial"), 0o600); err != nil {
			return err
		}
		return apperr.New(apperr.CodeEngineFailed, "失败", "重试")
	}
	_, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z",
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeEngineFailed {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out.7z.easyzip-part")); !os.IsNotExist(statErr) {
		t.Fatalf("part should be removed: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out.7z")); !os.IsNotExist(statErr) {
		t.Fatalf("final should not exist: %v", statErr)
	}
}

func TestCompressTestAfter(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "out.zip")
	if _, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: dest, Format: "zip", Password: "pw", TestAfter: true,
	}); err != nil {
		t.Fatal(err)
	}
	if len(eng.tests) != 1 || eng.tests[0].Archive != dest+".easyzip-part" || eng.tests[0].Password != "pw" {
		t.Fatalf("tests = %+v", eng.tests)
	}
}

func TestCompressTestFailureKeepsNoOutput(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.testErr = apperr.New(apperr.CodeArchiveCorrupt, "损坏", "重试")
	_, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.zip"), Format: "zip", TestAfter: true,
	})
	if err == nil {
		t.Fatal("test failure must fail the compress")
	}
	if _, statErr := os.Stat(filepath.Join(root, "out.zip.easyzip-part")); !os.IsNotExist(statErr) {
		t.Fatalf("part should be removed: %v", statErr)
	}
}

func TestCompressDeleteSourceRejected(t *testing.T) {
	svc, _, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z", DeleteSource: true,
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidRequest {
		t.Fatalf("err = %v", err)
	}
}

func TestCompressAuthorizeDenied(t *testing.T) {
	svc, _, root := newTestService(t, false)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z",
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeACLDenied {
		t.Fatalf("err = %v, want ACL_DENIED", err)
	}
}

func TestCompressRemovesStalePart(t *testing.T) {
	svc, _, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(root, "out.7z.easyzip-part")
	if err := os.WriteFile(part, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z",
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "out.7z"))
	if err != nil || string(b) != "archive" {
		t.Fatalf("content = %q err=%v", b, err)
	}
}

// writeVolumes 模拟 7zz -v：把分卷写到 <半成品>.001、.002。
func writeVolumes(req engine.CompressRequest) error {
	if err := os.WriteFile(req.Dest+".001", []byte("one"), 0o600); err != nil {
		return err
	}
	return os.WriteFile(req.Dest+".002", []byte("two"), 0o600)
}

func TestCompressSplitLandsVolumes(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.compress = func(_ context.Context, req engine.CompressRequest) error {
		return writeVolumes(req)
	}
	res, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z", SplitSize: "1m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Dest != filepath.Join(root, "out.7z.001") {
		t.Fatalf("dest = %q", res.Dest)
	}
	for _, name := range []string{"out.7z.001", "out.7z.002"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "out.7z.easyzip-part.001")); !os.IsNotExist(err) {
		t.Fatalf("part volume should be renamed: %v", err)
	}
}

func TestCompressSplitTestUsesFirstVolume(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.zip")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.compress = func(_ context.Context, req engine.CompressRequest) error {
		return writeVolumes(req)
	}
	if _, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.zip"), Format: "zip",
		SplitSize: "1m", TestAfter: true,
	}); err != nil {
		t.Fatal(err)
	}
	if len(eng.tests) != 1 || eng.tests[0].Archive != filepath.Join(root, "out.zip.easyzip-part.001") {
		t.Fatalf("tests = %+v", eng.tests)
	}
}

func TestCompressSplitFailureRemovesVolumes(t *testing.T) {
	svc, eng, root := newTestService(t, true)
	src := filepath.Join(root, "a.7z")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.compress = func(_ context.Context, req engine.CompressRequest) error {
		if err := writeVolumes(req); err != nil {
			return err
		}
		return apperr.New(apperr.CodeEngineFailed, "失败", "重试")
	}
	_, err := svc.Compress(context.Background(), Request{
		UID: 1000, Sources: []string{src}, Dest: filepath.Join(root, "out.7z"), Format: "7z", SplitSize: "1m",
	})
	if err == nil {
		t.Fatal("want error")
	}
	vols, _ := filepath.Glob(filepath.Join(root, "out.7z.easyzip-part.*"))
	if len(vols) != 0 {
		t.Fatalf("volumes should be removed: %v", vols)
	}
}

func TestPartSizeSumsVolumes(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "out.7z.easyzip-part")
	if err := os.WriteFile(part+".001", []byte("1234"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part+".002", []byte("56"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := PartSize(part); got != 6 {
		t.Fatalf("size = %d", got)
	}
}
