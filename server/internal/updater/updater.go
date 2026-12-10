// Package updater 实现热更新的版本目录、上传校验、指针切换与回滚。
//
// 版本布局（ADR 0005）：
//
//	$TRIM_PKGVAR/versions/<ver>/easyzip   新后端二进制，0700 目录 / 0755 文件
//	$TRIM_PKGVAR/versions/<ver>/          其余同版本载荷（暂不使用）
//	$TRIM_PKGVAR/current                  当前版本指针（0600，内容为版本号；缺失表示内置版本）
//	$TRIM_PKGVAR/previous                 上一版指针，供回滚
//	$TRIM_PKGVAR/pending-update           已切换未确认的版本（看门狗 30s 后检查 healthz）
//	$TRIM_PKGVAR/rollback.json            最近一次回滚记录
//	$TRIM_PKGVAR/www                      热更前端；缺失时回退 target/www
//	$TRIM_PKGVAR/www.previous             上一版热更前端，供回滚
package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"easyzip/internal/apperr"
)

const (
	// MaxUpload 是单次上传上限（200MB，SPEC §9.2 / ADR 0005）。
	MaxUpload = 200 << 20
)

var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// Manifest 是热更 zip 根目录的 manifest.json。
type Manifest struct {
	Version        string `json:"version"`
	BackendSHA256  string `json:"backendSha256"`
	FrontendSHA256 string `json:"frontendSha256"`
}

// Result 是一次成功安装的结果。
type Result struct {
	Version  string `json:"version"`
	Previous string `json:"previous,omitempty"`
	Frontend bool   `json:"frontend"`
	Binary   string `json:"-"`
}

// Status 是热更状态，供设置页展示。
type Status struct {
	Current      string `json:"current"`
	Previous     string `json:"previous,omitempty"`
	Builtin      string `json:"builtin"`
	Pending      string `json:"pending,omitempty"`
	RolledBack   bool   `json:"rolledBack"`
	RollbackFrom string `json:"rollbackFrom,omitempty"`
	RollbackTo   string `json:"rollbackTo,omitempty"`
	RollbackAt   string `json:"rollbackAt,omitempty"`
}

type rollbackRecord struct {
	From string `json:"from"`
	To   string `json:"to"`
	At   string `json:"at"`
	Auto bool   `json:"auto"`
}

// Service 串行处理热更请求。
type Service struct {
	DataDir        string
	BuiltinVersion string
	BuiltinBinary  string
	CmdMain        string

	mu   sync.Mutex
	busy bool
}

// New 创建热更服务。cmdMain 用于切换后拉起 30 秒看门狗，可为空（开发环境）。
func New(dataDir, builtinVersion, builtinBinary, cmdMain string) *Service {
	return &Service{
		DataDir:        dataDir,
		BuiltinVersion: builtinVersion,
		BuiltinBinary:  builtinBinary,
		CmdMain:        cmdMain,
	}
}

func (s *Service) versionsDir() string  { return filepath.Join(s.DataDir, "versions") }
func (s *Service) currentPath() string  { return filepath.Join(s.DataDir, "current") }
func (s *Service) previousPath() string { return filepath.Join(s.DataDir, "previous") }
func (s *Service) rollbackPath() string { return filepath.Join(s.DataDir, "rollback.json") }
func (s *Service) pendingPath() string  { return filepath.Join(s.DataDir, "pending-update") }

// Status 读取当前指针与最近回滚记录。
func (s *Service) Status() Status {
	st := Status{
		Current:  s.BuiltinVersion,
		Previous: readVersionFile(s.previousPath()),
		Builtin:  s.BuiltinVersion,
		Pending:  readVersionFile(s.pendingPath()),
	}
	if cur := readVersionFile(s.currentPath()); cur != "" {
		st.Current = cur
	}
	if b, err := os.ReadFile(s.rollbackPath()); err == nil {
		var rec rollbackRecord
		if json.Unmarshal(b, &rec) == nil {
			st.RolledBack = true
			st.RollbackFrom = rec.From
			st.RollbackTo = rec.To
			st.RollbackAt = rec.At
		}
	}
	return st
}

// CanRollback 报告是否存在热更版本可回退（current 指针存在即说明曾安装过热更）。
func (s *Service) CanRollback() bool {
	return readVersionFile(s.currentPath()) != ""
}

// ClearRollback 清除回滚标记（管理员确认后）。
func (s *Service) ClearRollback() error {
	err := os.Remove(s.rollbackPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Install 保存上传文件并安装新版本，返回需要 exec 的二进制路径。
func (s *Service) Install(ctx context.Context, src io.Reader, filename, wantSHA string) (Result, error) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "已有热更正在进行", "等待当前热更结束后重试")
	}
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()

	if err := os.MkdirAll(s.versionsDir(), 0o700); err != nil {
		return Result{}, apperr.Wrap(err, "创建版本目录失败")
	}
	tmp, err := os.MkdirTemp(s.versionsDir(), ".upload-")
	if err != nil {
		return Result{}, apperr.Wrap(err, "创建上传临时目录失败")
	}
	defer os.RemoveAll(tmp)

	upload := filepath.Join(tmp, "upload")
	sum, size, err := saveUpload(upload, src)
	if err != nil {
		return Result{}, err
	}
	if size == 0 {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "上传文件为空", "重新选择更新包")
	}
	if wantSHA != "" {
		wantSHA = strings.ToLower(strings.TrimSpace(wantSHA))
		if len(wantSHA) != 64 || !isHex(wantSHA) {
			return Result{}, apperr.New(apperr.CodeInvalidRequest, "sha256 格式不正确", "填写 64 位十六进制校验值")
		}
		if sum != wantSHA {
			return Result{}, apperr.New(apperr.CodeInvalidRequest, "sha256 校验失败", "确认更新包未被修改后重试")
		}
	}

	var res Result
	if isZip(upload) || strings.HasSuffix(strings.ToLower(filename), ".zip") {
		res, err = s.installZip(upload, tmp)
	} else {
		res, err = s.installBinary(ctx, upload, tmp)
	}
	if err != nil {
		return Result{}, err
	}
	if err := s.activate(res.Version, res.Binary, res.Frontend); err != nil {
		return Result{}, err
	}
	res.Binary = filepath.Join(s.versionsDir(), res.Version, "easyzip")
	res.Previous = readVersionFile(s.previousPath())
	_ = s.ClearRollback()
	return res, nil
}

// installBinary 校验单传二进制，并用 --version 读取版本号。
func (s *Service) installBinary(ctx context.Context, upload, tmp string) (Result, error) {
	if err := validateELF(upload); err != nil {
		return Result{}, err
	}
	if err := os.Chmod(upload, 0o755); err != nil {
		return Result{}, apperr.Wrap(err, "设置临时二进制权限失败")
	}
	ver, err := binaryVersion(ctx, upload)
	if err != nil {
		return Result{}, err
	}
	stage := filepath.Join(tmp, "stage")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return Result{}, apperr.Wrap(err, "创建暂存目录失败")
	}
	if err := copyFile(upload, filepath.Join(stage, "easyzip"), 0o755); err != nil {
		return Result{}, err
	}
	return Result{Version: ver, Binary: filepath.Join(stage, "easyzip")}, nil
}

// installZip 校验 zip 中的 manifest.json、后端 sha256 与前端树哈希。
func (s *Service) installZip(upload, tmp string) (Result, error) {
	zr, err := zip.OpenReader(upload)
	if err != nil {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "更新包不是有效的 zip", "重新打包后重试")
	}
	defer zr.Close()

	stage := filepath.Join(tmp, "stage")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return Result{}, apperr.Wrap(err, "创建暂存目录失败")
	}

	var manifest Manifest
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		name, err := cleanZipName(f.Name)
		if err != nil {
			return Result{}, err
		}
		if name == "" {
			continue
		}
		entries[name] = f
	}
	manifestFile, ok := entries["manifest.json"]
	if !ok {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "更新包缺少 manifest.json", "zip 必须包含 version 与前后端 sha256")
	}
	manifest, err = readManifest(manifestFile)
	if err != nil {
		return Result{}, err
	}
	if !versionPattern.MatchString(manifest.Version) {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "manifest.json 的 version 不合法", "使用字母、数字与 . _ + -，最长 64 字符")
	}

	var backendEntry *zip.File
	if e, ok := entries["easyzip"]; ok {
		backendEntry = e
	} else if e, ok := entries["bin/easyzip"]; ok {
		backendEntry = e
	} else {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "更新包缺少 easyzip 二进制", "zip 根目录放 easyzip 或 bin/easyzip")
	}
	backendSHA := strings.ToLower(strings.TrimSpace(manifest.BackendSHA256))
	if len(backendSHA) != 64 || !isHex(backendSHA) {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "manifest.json 缺少有效的 backendSha256", "填写 64 位十六进制校验值")
	}
	binPath := filepath.Join(stage, "easyzip")
	gotSHA, _, err := extractZipFile(backendEntry, binPath, 0o755)
	if err != nil {
		return Result{}, err
	}
	if gotSHA != backendSHA {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "后端二进制 sha256 与 manifest.json 不符", "重新打包后重试")
	}
	if err := validateELF(binPath); err != nil {
		return Result{}, err
	}

	hasFrontend := false
	for name, f := range entries {
		if name == "manifest.json" || name == "easyzip" || name == "bin/easyzip" {
			continue
		}
		if !strings.HasPrefix(name, "www/") {
			continue
		}
		hasFrontend = true
		rel := strings.TrimPrefix(name, "www/")
		if rel == "" {
			continue
		}
		dst := filepath.Join(stage, "www", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return Result{}, apperr.Wrap(err, "创建前端暂存目录失败")
		}
		if _, _, err := extractZipFile(f, dst, 0o644); err != nil {
			return Result{}, err
		}
	}
	if hasFrontend {
		frontSHA := strings.ToLower(strings.TrimSpace(manifest.FrontendSHA256))
		if len(frontSHA) != 64 || !isHex(frontSHA) {
			return Result{}, apperr.New(apperr.CodeInvalidRequest, "manifest.json 缺少有效的 frontendSha256", "填写 64 位十六进制校验值")
		}
		got, err := hashTree(filepath.Join(stage, "www"))
		if err != nil {
			return Result{}, err
		}
		if got != frontSHA {
			return Result{}, apperr.New(apperr.CodeInvalidRequest, "前端资源 sha256 与 manifest.json 不符", "重新打包后重试")
		}
	}
	return Result{Version: manifest.Version, Binary: binPath, Frontend: hasFrontend}, nil
}

// activate 把暂存目录原子地落到 versions/<ver>，并更新 current/previous/pending。
func (s *Service) activate(version, binary string, frontend bool) error {
	if !versionPattern.MatchString(version) {
		return apperr.New(apperr.CodeInvalidRequest, "版本号不合法", "使用字母、数字与 . _ + -，最长 64 字符")
	}
	if version == s.statusCurrent() {
		return apperr.New(apperr.CodeInvalidRequest, "新版本与当前版本相同", "换一个版本号后重试")
	}

	final := filepath.Join(s.versionsDir(), version)
	if _, err := os.Stat(final); err == nil {
		if version == readVersionFile(s.currentPath()) {
			return apperr.New(apperr.CodeInvalidRequest, "当前运行的版本不能被覆盖", "等待回滚或提升版本号")
		}
		if err := os.RemoveAll(final); err != nil {
			return apperr.Wrap(err, "清理旧版本目录失败")
		}
	}
	stageDir := filepath.Dir(binary)
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return apperr.Wrap(err, "设置版本目录权限失败")
	}
	if err := os.Rename(stageDir, final); err != nil {
		return apperr.Wrap(err, "落盘新版本失败")
	}
	installed := filepath.Join(final, "easyzip")
	if err := os.Chmod(installed, 0o755); err != nil {
		return apperr.Wrap(err, "设置二进制权限失败")
	}

	if frontend {
		if err := s.installFrontend(filepath.Join(final, "www")); err != nil {
			return err
		}
	}

	old := readVersionFile(s.currentPath())
	if old != "" {
		if err := writeFileAtomic(s.previousPath(), []byte(old), 0o600); err != nil {
			return apperr.Wrap(err, "写入上一版指针失败")
		}
	} else {
		_ = os.Remove(s.previousPath())
	}
	_ = writeFileAtomic(s.pendingPath(), []byte(version), 0o600)
	if err := writeFileAtomic(s.currentPath(), []byte(version), 0o600); err != nil {
		return apperr.Wrap(err, "写入版本指针失败")
	}
	s.prune(version, old)
	return nil
}

// prune 只保留当前版与上一版，其余历史版本目录删除（ADR 0005）。
// 正在运行的进程已持有旧文件的 inode，删除目录不影响它。
func (s *Service) prune(current, previous string) {
	entries, err := os.ReadDir(s.versionsDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".upload-") || name == current || name == previous {
			continue
		}
		_ = os.RemoveAll(filepath.Join(s.versionsDir(), name))
	}
}

// installFrontend 把新前端切到 $TRIM_PKGVAR/www，旧目录保留为 www.previous。
func (s *Service) installFrontend(stageWWW string) error {
	if _, err := os.Stat(stageWWW); err != nil {
		return nil
	}
	www := filepath.Join(s.DataDir, "www")
	prev := filepath.Join(s.DataDir, "www.previous")
	if _, err := os.Stat(www); err == nil {
		_ = os.RemoveAll(prev)
		if err := os.Rename(www, prev); err != nil {
			return apperr.Wrap(err, "备份旧前端失败")
		}
	}
	if err := os.Rename(stageWWW, www); err != nil {
		return apperr.Wrap(err, "切换前端目录失败")
	}
	return nil
}

// Rollback 切回上一版或内置版本，返回需要 exec 的二进制。
func (s *Service) Rollback() (Result, error) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "已有热更正在进行", "等待当前热更结束后重试")
	}
	s.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()
	cur := readVersionFile(s.currentPath())
	if cur == "" {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "当前已是内置版本", "没有可回滚的版本")
	}
	prev := readVersionFile(s.previousPath())
	target := s.BuiltinBinary
	targetVersion := s.BuiltinVersion
	restored := false
	if prev != "" {
		candidate := filepath.Join(s.versionsDir(), prev, "easyzip")
		if _, err := os.Stat(candidate); err == nil {
			target = candidate
			targetVersion = prev
			restored = true
		}
	}
	if target == "" {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "找不到可回滚的二进制", "重新安装 fpk")
	}
	if !restored {
		_ = os.Remove(s.currentPath())
	} else if err := writeFileAtomic(s.currentPath(), []byte(prev), 0o600); err != nil {
		return Result{}, apperr.Wrap(err, "写入回滚指针失败")
	}
	_ = os.Remove(s.previousPath())
	_ = os.Remove(s.pendingPath())
	_ = swapFrontendBack(s.DataDir, restored)
	rec := rollbackRecord{From: cur, To: targetVersion, At: time.Now().UTC().Format(time.RFC3339), Auto: false}
	_ = writeJSON(s.rollbackPath(), rec, 0o600)
	return Result{Version: targetVersion, Previous: cur, Binary: target}, nil
}

// StartWatchdog 在 exec 前拉起 cmd/main 的 30 秒健康检查。
// version 是刚切换到的版本；看门狗确认 healthz 后清除 pending-update，
// 超时则回滚指针并重新启动。manual rollback 不启动看门狗，避免循环回滚。
func (s *Service) StartWatchdog(version string) error {
	if s.CmdMain == "" || version == "" {
		return nil
	}
	cmd := exec.Command(s.CmdMain, "watchdog", version)
	cmd.Env = os.Environ()
	configureWatchdog(cmd)
	if err := cmd.Start(); err != nil {
		return apperr.Wrap(err, "启动热更看门狗失败")
	}
	return cmd.Process.Release()
}

func (s *Service) statusCurrent() string {
	if cur := readVersionFile(s.currentPath()); cur != "" {
		return cur
	}
	return s.BuiltinVersion
}

func saveUpload(dst string, src io.Reader) (string, int64, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, apperr.Wrap(err, "创建上传文件失败")
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, MaxUpload+1))
	if err != nil {
		return "", 0, apperr.Wrap(err, "读取上传内容失败")
	}
	if n > MaxUpload {
		return "", 0, apperr.New(apperr.CodeInvalidRequest, "更新包超过 200MB", "缩小更新包后重试")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func isZip(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return bytes.Equal(magic[:], []byte{'P', 'K', 3, 4})
}

func validateELF(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return apperr.Wrap(err, "读取更新包失败")
	}
	defer f.Close()
	ef, err := elf.NewFile(f)
	if err != nil {
		return apperr.New(apperr.CodeInvalidRequest, "更新包不是 ELF 二进制", "上传 Linux x86_64 的 easyzip 或包含它的 zip")
	}
	if ef.Machine != elf.EM_X86_64 {
		return apperr.New(apperr.CodeInvalidRequest, "更新包不是 x86_64 架构", "当前版本只支持 x86_64")
	}
	for _, prog := range ef.Progs {
		if prog.Type == elf.PT_INTERP {
			return apperr.New(apperr.CodeInvalidRequest, "更新包是动态链接二进制", "上传静态编译的 easyzip")
		}
	}
	if libs, err := ef.ImportedLibraries(); err == nil && len(libs) > 0 {
		return apperr.New(apperr.CodeInvalidRequest, "更新包依赖动态库", "上传静态编译的 easyzip")
	}
	return nil
}

func binaryVersion(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	out, err := cmd.Output()
	if err != nil {
		return "", apperr.New(apperr.CodeInvalidRequest, "无法读取新版本号", "确认上传的是 easyzip 二进制")
	}
	ver := strings.TrimSpace(string(out))
	if !versionPattern.MatchString(ver) {
		return "", apperr.New(apperr.CodeInvalidRequest, "新版本号不合法", "二进制 --version 输出版本号")
	}
	return ver, nil
}

func readManifest(f *zip.File) (Manifest, error) {
	rc, err := f.Open()
	if err != nil {
		return Manifest{}, apperr.Wrap(err, "读取 manifest.json 失败")
	}
	defer rc.Close()
	var m Manifest
	dec := json.NewDecoder(io.LimitReader(rc, 64<<10))
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, apperr.New(apperr.CodeInvalidRequest, "manifest.json 格式不正确", "检查 version 与 sha256 字段")
	}
	return m, nil
}

func cleanZipName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	clean := path.Clean(name)
	if clean == "." {
		return "", nil
	}
	if strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", apperr.New(apperr.CodeInvalidRequest, "更新包包含非法路径", "重新打包后重试")
	}
	return clean, nil
}

func extractZipFile(f *zip.File, dst string, mode os.FileMode) (string, int64, error) {
	if f.FileInfo().Mode()&os.ModeSymlink != 0 {
		return "", 0, apperr.New(apperr.CodeInvalidRequest, "更新包包含符号链接", "重新打包后重试")
	}
	rc, err := f.Open()
	if err != nil {
		return "", 0, apperr.Wrap(err, "读取更新包条目失败")
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return "", 0, apperr.Wrap(err, "写入更新包条目失败")
	}
	defer out.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(rc, MaxUpload+1))
	if err != nil {
		return "", 0, apperr.Wrap(err, "解包失败")
	}
	if n > MaxUpload {
		return "", 0, apperr.New(apperr.CodeInvalidRequest, "更新包条目过大", "缩小更新包后重试")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// hashTree 计算 www 目录的稳定哈希：按相对路径排序，逐文件记录路径 + 内容哈希。
func hashTree(root string) (string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", apperr.Wrap(err, "读取前端目录失败")
	}
	sort.Strings(files)
	h := sha256.New()
	for _, p := range files {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(h, "%s\x00%s\n", filepath.ToSlash(rel), hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return apperr.Wrap(err, "读取暂存二进制失败")
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return apperr.Wrap(err, "写入版本二进制失败")
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return apperr.Wrap(err, "复制版本二进制失败")
	}
	return nil
}

// swapFrontendBack 回滚前端：回到内置版本时删除热更前端与备份，回落到
// target/www；回到上一热更版本时优先用 www.previous，没有则保留当前热更前端
// （二进制单更时上一版前端本来就还在 www/）。
func swapFrontendBack(dataDir string, restored bool) error {
	www := filepath.Join(dataDir, "www")
	prev := filepath.Join(dataDir, "www.previous")
	if !restored {
		_ = os.RemoveAll(prev)
		return os.RemoveAll(www)
	}
	if _, err := os.Stat(prev); err != nil {
		return nil
	}
	if err := os.RemoveAll(www); err != nil {
		return err
	}
	return os.Rename(prev, www)
}

func readVersionFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func writeFileAtomic(p string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, p)
}

func writeJSON(p string, v any, mode os.FileMode) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, b, mode)
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
