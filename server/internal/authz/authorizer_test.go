package authz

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
	"easyzip/internal/paths"
	"easyzip/internal/platform"
)

type fakeChecker struct {
	acls []platform.ACL
	err  error
	got  []string
}

func (f *fakeChecker) CheckUserACL(_ context.Context, _ int, paths []string) ([]platform.ACL, error) {
	f.got = append([]string(nil), paths...)
	if f.err != nil {
		return nil, f.err
	}
	return f.acls, nil
}

func setupRoot(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	file := filepath.Join(real, "a.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	return real, file
}

func TestCheckOperations(t *testing.T) {
	root, file := setupRoot(t)
	guard := paths.NewGuard([]string{root})
	checker := &fakeChecker{acls: []platform.ACL{{Path: file, Readable: true, Writable: false, Deletable: true}}}
	a := New(guard, checker)

	got, err := a.Check(t.Context(), 1000, OpRead, file)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || got[0] != file {
		t.Fatalf("paths = %#v", got)
	}
	if _, err := a.Check(t.Context(), 1000, OpWrite, file); codeOf(err) != apperr.CodeACLDenied {
		t.Fatalf("write code = %v, want ACL_DENIED", codeOf(err))
	}
	if _, err := a.Check(t.Context(), 1000, OpDelete, file); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestCheckPathsKeepsPerPathResults(t *testing.T) {
	root, file := setupRoot(t)
	other := filepath.Join(root, "b.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing.txt")
	checker := &fakeChecker{acls: []platform.ACL{
		{Path: file, Readable: true},
		{Path: other, Readable: false},
	}}
	a := New(paths.NewGuard([]string{root}), checker)
	results, err := a.CheckPaths(t.Context(), 1000, OpRead, file, other, missing, file)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("results = %d, want 4", len(results))
	}
	if results[0].Err != nil || results[0].Path != file {
		t.Fatalf("results[0] = %+v", results[0])
	}
	if codeOf(results[1].Err) != apperr.CodeACLDenied {
		t.Fatalf("results[1] = %+v", results[1])
	}
	if codeOf(results[2].Err) != apperr.CodePathNotFound {
		t.Fatalf("results[2] = %+v", results[2])
	}
	if results[3].Err != nil {
		t.Fatalf("duplicate should pass: %+v", results[3])
	}
	if len(checker.got) != 2 {
		t.Fatalf("platform paths = %#v, want 2 unique", checker.got)
	}
}

func TestCheckAccessMixedOps(t *testing.T) {
	root, file := setupRoot(t)
	checker := &fakeChecker{acls: []platform.ACL{
		{Path: file, Readable: true, Writable: false},
		{Path: root, Readable: true, Writable: true},
	}}
	a := New(paths.NewGuard([]string{root}), checker)
	read, write, err := a.CheckAccess(t.Context(), 1000, []string{file}, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 || read[0].Err != nil {
		t.Fatalf("read = %+v", read)
	}
	if len(write) != 1 || write[0].Err != nil {
		t.Fatalf("write = %+v", write)
	}
	if len(checker.got) != 2 {
		t.Fatalf("platform paths = %#v, want 2", checker.got)
	}
}

func TestCheckDeduplicates(t *testing.T) {
	root, file := setupRoot(t)
	a := New(paths.NewGuard([]string{root}), &fakeChecker{acls: []platform.ACL{{Path: file, Readable: true}}})
	got, err := a.Check(t.Context(), 1000, OpRead, file, file)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
}

func TestCheckRejectsBadPaths(t *testing.T) {
	root, file := setupRoot(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New(paths.NewGuard([]string{root}), &fakeChecker{})
	cases := []struct {
		name string
		path string
		want apperr.Code
	}{
		{"relative", "a.txt", apperr.CodePathNotFound},
		{"nul", file + "\x00x", apperr.CodePathNotFound},
		{"dotdot", root + "/../x", apperr.CodePathNotAuthorized},
		{"outside", outside, apperr.CodePathNotAuthorized},
		{"missing", filepath.Join(root, "nope"), apperr.CodePathNotFound},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := a.Check(t.Context(), 1000, OpRead, tt.path); codeOf(err) != tt.want {
				t.Fatalf("code = %v, want %v (err=%v)", codeOf(err), tt.want, err)
			}
		})
	}
}

func TestCheckFallsBackToFilesystem(t *testing.T) {
	root, file := setupRoot(t)
	guard := paths.NewGuard([]string{root})

	// 平台接口报错：退回文件系统权限，可读路径放行。
	a := New(guard, &fakeChecker{err: errors.New("platform down")})
	if _, err := a.Check(t.Context(), 1000, OpRead, file); err != nil {
		t.Fatalf("checker error fallback read: %v", err)
	}
	if _, err := a.Check(t.Context(), 1000, OpWrite, file); err != nil {
		t.Fatalf("checker error fallback write: %v", err)
	}
	if _, err := a.Check(t.Context(), 1000, OpDelete, file); err != nil {
		t.Fatalf("checker error fallback delete: %v", err)
	}

	// 平台返回缺失条目：同样按文件系统权限兜底。
	a = New(guard, &fakeChecker{acls: []platform.ACL{{Path: filepath.Join(root, "other"), Readable: true}}})
	if _, err := a.Check(t.Context(), 1000, OpRead, file); err != nil {
		t.Fatalf("missing acl fallback: %v", err)
	}

	// checker 为 nil（平台未配置）也走文件系统兜底。
	a = New(guard, nil)
	if _, err := a.Check(t.Context(), 1000, OpRead, file); err != nil {
		t.Fatalf("nil checker fallback: %v", err)
	}

	if _, err := a.Check(t.Context(), 0, OpRead, file); codeOf(err) != apperr.CodeAuthRequired {
		t.Fatalf("uid 0 code = %v", codeOf(err))
	}
	var nilA *Authorizer
	if _, err := nilA.Check(t.Context(), 1000, OpRead, file); err == nil {
		t.Fatal("nil authorizer: want error")
	}
}

func TestCheckExplicitDenyStaysDenied(t *testing.T) {
	root, file := setupRoot(t)
	a := New(paths.NewGuard([]string{root}), &fakeChecker{acls: []platform.ACL{
		{Path: file, Readable: false, Writable: false, Deletable: false},
	}})
	if _, err := a.Check(t.Context(), 1000, OpRead, file); codeOf(err) != apperr.CodeACLDenied {
		t.Fatalf("explicit deny code = %v", codeOf(err))
	}
}

func TestCheckPathsFallbackOnPlatformError(t *testing.T) {
	root, file := setupRoot(t)
	missing := filepath.Join(root, "missing.txt")
	a := New(paths.NewGuard([]string{root}), &fakeChecker{err: errors.New("platform down")})
	results, err := a.CheckPaths(t.Context(), 1000, OpRead, file, missing)
	if err != nil {
		t.Fatalf("CheckPaths: %v", err)
	}
	if results[0].Err != nil {
		t.Fatalf("readable file fallback = %+v", results[0])
	}
	if codeOf(results[1].Err) != apperr.CodePathNotFound {
		t.Fatalf("missing file = %+v", results[1])
	}
}

func TestCheckSymlinkEscape(t *testing.T) {
	root, _ := setupRoot(t)
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	a := New(paths.NewGuard([]string{root}), &fakeChecker{})
	if _, err := a.Check(t.Context(), 1000, OpRead, link); codeOf(err) != apperr.CodePathNotAuthorized {
		t.Fatalf("code = %v, want PATH_NOT_AUTHORIZED", codeOf(err))
	}
}

func TestUserDirs(t *testing.T) {
	dir := t.TempDir()
	u := NewUserDirs(dir)
	got, err := u.Ensure(1000)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "users", "1000"); got != want {
		t.Fatalf("dir = %q, want %q", got, want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(got)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("perm = %o, want 700", perm)
		}
	}
	again, err := u.Ensure(1000)
	if err != nil || again != got {
		t.Fatalf("second Ensure = %q, %v", again, err)
	}
	if _, err := u.Ensure(0); codeOf(err) != apperr.CodeAuthRequired {
		t.Fatalf("uid 0 code = %v", codeOf(err))
	}
}

func TestUserDirsCorrectsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows chmod is limited")
	}
	dir := t.TempDir()
	userDir := filepath.Join(dir, "users", "1000")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewUserDirs(dir).Ensure(1000); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(userDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("perm = %o, want 700", perm)
	}
}

func TestUserDirsConcurrent(t *testing.T) {
	u := NewUserDirs(t.TempDir())
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := u.Ensure(1000); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Ensure: %v", err)
	}
}

func TestUserDirsRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "users"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "users", "1000")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewUserDirs(dir).Ensure(1000); err == nil {
		t.Fatal("want error for symlink user dir")
	}
}

func TestUserDirsRejectsSymlinkUsersRoot(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "users")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewUserDirs(dir).Ensure(1000); err == nil {
		t.Fatal("want error for symlink users root")
	}
}

func TestFormatOp(t *testing.T) {
	if FormatOp(OpRead) != "read" || FormatOp(OpWrite) != "write" || FormatOp(OpDelete) != "delete" {
		t.Fatal("unexpected operation strings")
	}
}

func codeOf(err error) apperr.Code {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestHasDotDot(t *testing.T) {
	cases := map[string]bool{
		"/a/../b":     true,
		"/a/b":        false,
		"../a":        true,
		"a..b":        false,
		"/a/..hidden": false,
	}
	for p, want := range cases {
		if got := hasDotDot(p); got != want {
			t.Fatalf("hasDotDot(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestCheckerReceivesRealPaths(t *testing.T) {
	root, file := setupRoot(t)
	checker := &fakeChecker{acls: []platform.ACL{{Path: file, Readable: true}}}
	a := New(paths.NewGuard([]string{root}), checker)
	if _, err := a.Check(t.Context(), 1000, OpRead, file); err != nil {
		t.Fatal(err)
	}
	if len(checker.got) != 1 || !strings.HasPrefix(checker.got[0], root) {
		t.Fatalf("checker got %#v", checker.got)
	}
}
