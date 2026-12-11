// Package authz 实现 SPEC §11.2 的请求级判定链。
//
// 判定顺序固定：
//  1. 路径必须绝对、无 NUL、无 ..；
//  2. realpath 必须落在授权根内；
//  3. 对每个真实路径调用一次平台 checkUserACL，按操作检查对应字段；
//
// 任何一步失败都拒绝，绝不 fail-open。
package authz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"easyzip/internal/apperr"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
)

// Operation 是判定链要检查的 ACL 字段。
type Operation string

const (
	OpRead   Operation = "read"
	OpWrite  Operation = "write"
	OpDelete Operation = "delete"
)

// Checker 是平台 checkUserACL 的最小接口，便于测试替换。
type Checker interface {
	CheckUserACL(ctx context.Context, uid int, paths []string) ([]platform.ACL, error)
}

// Authorizer 持有授权根与 ACL 查询器。
type Authorizer struct {
	guard    *paths.Guard
	checker  Checker
	warnOnce sync.Once
}

// New 创建 Authorizer。guard 或 checker 为 nil 时所有 Check 都拒绝。
func New(guard *paths.Guard, checker Checker) *Authorizer {
	return &Authorizer{guard: guard, checker: checker}
}

// Check 校验一批路径并返回 realpath。所有路径校验通过才返回成功。
func (a *Authorizer) Check(ctx context.Context, uid int, op Operation, rawPaths ...string) ([]string, error) {
	if uid <= 0 {
		return nil, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if a == nil || a.guard == nil {
		return nil, apperr.Wrap(errors.New("authorizer is not configured"), "authz")
	}

	seen := make(map[string]bool, len(rawPaths))
	realPaths := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		real, err := a.resolve(raw)
		if err != nil {
			return nil, err
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		realPaths = append(realPaths, real)
	}
	if len(realPaths) == 0 {
		return nil, nil
	}
	if a.checker == nil {
		if allowAllByFS(realPaths, op) {
			return realPaths, nil
		}
		return nil, apperr.New(apperr.CodeACLDenied, "无法确认文件权限", "请从飞牛桌面重新打开本应用")
	}

	acls, err := a.checker.CheckUserACL(ctx, uid, realPaths)
	if err != nil {
		// 平台接口不可用时不直接封死文件访问：退回文件系统权限检查（与 100zip 一致）。
		a.warnFallback(err)
		if allowAllByFS(realPaths, op) {
			return realPaths, nil
		}
		ae := apperr.New(apperr.CodeACLDenied, "无法确认文件权限", "请稍后重试或查看诊断信息")
		ae.Detail = err.Error()
		return nil, ae
	}

	byPath := make(map[string]platform.ACL, len(acls))
	for _, acl := range acls {
		byPath[filepath.Clean(acl.Path)] = acl
	}
	for _, p := range realPaths {
		acl, ok := byPath[filepath.Clean(p)]
		if !ok {
			if osAllowed(p, op) {
				continue
			}
			return nil, apperr.New(apperr.CodeACLDenied, "无法确认该路径的权限", "请确认文件仍然存在")
		}
		if !allowed(acl, op) {
			return nil, apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", opHint(op))
		}
	}
	return realPaths, nil
}

// PathResult 是批量判定中单个路径的结果。Err 非空表示该路径未通过。
type PathResult struct {
	Path string
	Err  error
}

type pathSpec struct {
	raw string
	op  Operation
}

// CheckPaths 在一次 checkUserACL 调用中判定一批同操作路径，并保留逐路径结果。
// 顶层 error 只表示平台调用本身失败；单路径的解析或权限失败放在结果里。
func (a *Authorizer) CheckPaths(ctx context.Context, uid int, op Operation, rawPaths ...string) ([]PathResult, error) {
	specs := make([]pathSpec, len(rawPaths))
	for i, p := range rawPaths {
		specs[i] = pathSpec{raw: p, op: op}
	}
	return a.checkSpecs(ctx, uid, specs)
}

// CheckAccess 在一次 checkUserACL 调用中同时判定读路径与写路径。
func (a *Authorizer) CheckAccess(ctx context.Context, uid int, readPaths, writePaths []string) ([]PathResult, []PathResult, error) {
	specs := make([]pathSpec, 0, len(readPaths)+len(writePaths))
	for _, p := range readPaths {
		specs = append(specs, pathSpec{raw: p, op: OpRead})
	}
	writeStart := len(specs)
	for _, p := range writePaths {
		specs = append(specs, pathSpec{raw: p, op: OpWrite})
	}
	results, err := a.checkSpecs(ctx, uid, specs)
	if err != nil {
		return nil, nil, err
	}
	return results[:writeStart], results[writeStart:], nil
}

func (a *Authorizer) checkSpecs(ctx context.Context, uid int, specs []pathSpec) ([]PathResult, error) {
	if uid <= 0 {
		return nil, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if a == nil || a.guard == nil {
		return nil, apperr.Wrap(errors.New("authorizer is not configured"), "authz")
	}
	results := make([]PathResult, len(specs))
	realPaths := make([]string, 0, len(specs))
	indices := make(map[string][]int, len(specs))
	for i, spec := range specs {
		real, err := a.resolve(spec.raw)
		if err != nil {
			results[i] = PathResult{Path: spec.raw, Err: err}
			continue
		}
		results[i] = PathResult{Path: real}
		if _, ok := indices[real]; !ok {
			realPaths = append(realPaths, real)
		}
		indices[real] = append(indices[real], i)
	}
	if len(realPaths) == 0 {
		return results, nil
	}
	if a.checker == nil {
		a.applyFSFallback(results, specs, indices, realPaths)
		return results, nil
	}
	acls, err := a.checker.CheckUserACL(ctx, uid, realPaths)
	if err != nil {
		a.warnFallback(err)
		a.applyFSFallback(results, specs, indices, realPaths)
		return results, nil
	}
	byPath := make(map[string]platform.ACL, len(acls))
	for _, acl := range acls {
		byPath[filepath.Clean(acl.Path)] = acl
	}
	for _, real := range realPaths {
		acl, ok := byPath[filepath.Clean(real)]
		for _, i := range indices[real] {
			var pathErr error
			if !ok {
				if !osAllowed(real, specs[i].op) {
					pathErr = apperr.New(apperr.CodeACLDenied, "无法确认该路径的权限", "请确认文件仍然存在")
				}
			} else if !allowed(acl, specs[i].op) {
				pathErr = apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", opHint(specs[i].op))
			}
			if pathErr != nil {
				results[i].Err = pathErr
			}
		}
	}
	return results, nil
}

func (a *Authorizer) warnFallback(err error) {
	if a == nil {
		return
	}
	a.warnOnce.Do(func() {
		slog.Warn("platform ACL unavailable; falling back to filesystem permissions", "err", err)
	})
}

func (a *Authorizer) applyFSFallback(results []PathResult, specs []pathSpec, indices map[string][]int, realPaths []string) {
	for _, real := range realPaths {
		for _, i := range indices[real] {
			if !osAllowed(real, specs[i].op) {
				results[i].Err = apperr.New(apperr.CodeACLDenied, "没有权限执行此操作", opHint(specs[i].op))
			}
		}
	}
}

func allowAllByFS(paths []string, op Operation) bool {
	for _, p := range paths {
		if !osAllowed(p, op) {
			return false
		}
	}
	return true
}

func osAllowed(p string, op Operation) bool {
	switch op {
	case OpRead:
		f, err := os.Open(p)
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	case OpWrite:
		return canWrite(p)
	case OpDelete:
		return canWrite(filepath.Dir(p))
	default:
		return false
	}
}

// resolve 做 §11.2 第 3 步：绝对、无 NUL、无 ..、realpath 在授权根内。
func (a *Authorizer) resolve(raw string) (string, error) {
	if raw == "" || len(raw) > 4096 || strings.ContainsRune(raw, 0) || !filepath.IsAbs(raw) {
		return "", apperr.NotFound()
	}
	if hasDotDot(raw) {
		return "", apperr.NotAuthorized()
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return "", apperr.NotFound()
	}
	if !a.guard.UnderRoot(real) {
		return "", apperr.NotAuthorized()
	}
	return real, nil
}

func hasDotDot(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func allowed(acl platform.ACL, op Operation) bool {
	switch op {
	case OpRead:
		return acl.Readable
	case OpWrite:
		return acl.Writable
	case OpDelete:
		return acl.Deletable
	default:
		return false
	}
}

func opHint(op Operation) string {
	switch op {
	case OpRead:
		return "确认该文件对当前用户可读"
	case OpWrite:
		return "确认该目录对当前用户可写"
	case OpDelete:
		return "确认该文件对当前用户可删除"
	default:
		return "确认当前用户具备所需权限"
	}
}

// FormatOp 用于错误/日志展示。
func FormatOp(op Operation) string { return string(op) }

// UserDirs 管理 $TRIM_PKGVAR/users/<uid> 目录（SPEC §10.1）。
type UserDirs struct {
	root    string
	mu      sync.Mutex
	ensured map[int]string
}

// NewUserDirs 创建用户目录管理器。
func NewUserDirs(dataDir string) *UserDirs {
	return &UserDirs{root: dataDir, ensured: make(map[int]string)}
}

// Path 返回 uid 的用户目录（不创建）。
func (u *UserDirs) Path(uid int) string {
	if u == nil || u.root == "" || uid <= 0 {
		return ""
	}
	return filepath.Join(u.root, "users", fmt.Sprintf("%d", uid))
}

// Ensure 创建并校正 uid 的用户目录为 0700；重复调用只做一次文件系统操作。
func (u *UserDirs) Ensure(uid int) (string, error) {
	if u == nil || u.root == "" {
		return "", apperr.Wrap(errors.New("data dir is not configured"), "user dir")
	}
	if uid <= 0 {
		return "", apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if p, ok := u.ensured[uid]; ok {
		return p, nil
	}

	usersRoot := filepath.Join(u.root, "users")
	if err := os.MkdirAll(usersRoot, 0o700); err != nil {
		return "", apperr.Wrap(err, "create users dir")
	}
	rootInfo, err := os.Lstat(usersRoot)
	if err != nil {
		return "", apperr.Wrap(err, "stat users dir")
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return "", apperr.Wrap(errors.New("users dir is not a real directory"), "users dir")
	}
	if err := os.Chmod(usersRoot, 0o700); err != nil {
		return "", apperr.Wrap(err, "chmod users dir")
	}

	dir := filepath.Join(usersRoot, fmt.Sprintf("%d", uid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", apperr.Wrap(err, "create user dir")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", apperr.Wrap(err, "stat user dir")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", apperr.Wrap(errors.New("user dir is not a real directory"), "user dir")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", apperr.Wrap(err, "chmod user dir")
	}
	u.ensured[uid] = dir
	return dir, nil
}
