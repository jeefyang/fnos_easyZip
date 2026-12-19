// Package store 负责 easyzip 的每用户私有文件。
//
// 所有数据位于 <root>/users/<uid>/ 下：目录 0700、文件 0600。写入由每用户
// 文件锁串行化，并以原子替换落盘，读者不会看到写了一半的 JSON。
//
// UID 校验刻意严格：只接受 1–10 位十进制数字，与可信身份头一致
// （auth §6.2）。UID 是路径的一部分，永远不能来自请求体或查询参数。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	dirMode  = 0o700
	fileMode = 0o600

	// maxFileSize 防止损坏或被恶意撑大的文件；真实文件都很小
	// （prefs、archive-meta、vault、jobs 分片）。
	maxFileSize = 64 << 20

	lockName = ".lock"
)

var uidPattern = regexp.MustCompile(`^[0-9]{1,10}$`)

// ErrInvalidUID 表示 uid 不能安全地用作目录名。
var ErrInvalidUID = errors.New("store: invalid uid")

// ErrInvalidFile 表示文件名不在已知的每用户文件集合内。
var ErrInvalidFile = errors.New("store: invalid file")

// File 是存储层拥有的文件。封闭集合用于阻止调用方透传文件名时产生路径穿越。
type File string

const (
	FilePrefs       File = "prefs.json"
	FileArchiveMeta File = "archive-meta.json"
	FileVault       File = "vault.json"
	FileJobs        File = "jobs.json"
	FileVaultKey    File = "vault.key"
)

var knownFiles = []File{FilePrefs, FileArchiveMeta, FileVault, FileJobs, FileVaultKey}

// Valid 报告 f 是否为已知的每用户文件。
func (f File) Valid() bool {
	for _, known := range knownFiles {
		if f == known {
			return true
		}
	}
	return false
}

// Store 是所有用户私有数据的根。
type Store struct {
	root  string
	users string
}

// New 打开存储根目录（不存在则创建）。它还会把已有的用户目录修正为 0700，
// 这是规格要求的启动校正，用于升级场景。
func New(root string) (*Store, error) {
	if root == "" {
		return nil, errors.New("store: empty root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store: resolve root: %w", err)
	}
	if err := ensureRealDir(abs, dirMode); err != nil {
		return nil, fmt.Errorf("store: root: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("store: eval root: %w", err)
	}

	s := &Store{root: real, users: filepath.Join(real, "users")}
	if err := ensureRealDir(s.users, dirMode); err != nil {
		return nil, fmt.Errorf("store: users dir: %w", err)
	}
	if err := s.Repair(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root 返回解析后的存储根。
func (s *Store) Root() string { return s.root }

// UserDir 返回用户私有目录，不存在则创建。
func (s *Store) UserDir(uid string) (string, error) {
	return s.ensureUser(uid)
}

// ensureUser 校验 uid、创建用户目录并返回其真实路径。它会拒绝 users 目录
// 本身和用户目录上的符号链接。
func (s *Store) ensureUser(uid string) (string, error) {
	if !uidPattern.MatchString(uid) {
		return "", fmt.Errorf("%w: %q", ErrInvalidUID, uid)
	}
	if err := checkRealDir(s.users); err != nil {
		return "", fmt.Errorf("store: users dir: %w", err)
	}

	dir := filepath.Join(s.users, uid)
	// Mkdir 是创建竞态：另一个写入者可能在我们检查与调用之间建好目录。
	// EEXIST 可以接受；下面的校验确认实际落盘的是什么，并拒绝符号链接或
	// 非目录。
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("store: create user dir: %w", err)
	}
	if err := checkRealDir(dir); err != nil {
		return "", fmt.Errorf("store: user %q: %w", uid, err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return "", fmt.Errorf("store: chmod user dir: %w", err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("store: eval user dir: %w", err)
	}
	if filepath.Dir(realDir) != s.users {
		return "", fmt.Errorf("store: user dir escapes users root")
	}
	return realDir, nil
}

// Repair 把已有用户目录校正为 0700、已知文件校正为 0600。符号链接保持原样，
// 绝不跟随。
func (s *Store) Repair() error {
	if err := os.Chmod(s.users, dirMode); err != nil {
		return fmt.Errorf("store: chmod users dir: %w", err)
	}
	entries, err := os.ReadDir(s.users)
	if err != nil {
		return fmt.Errorf("store: read users dir: %w", err)
	}
	for _, e := range entries {
		if !isRealDirEntry(e) {
			continue
		}
		if !uidPattern.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(s.users, e.Name())
		fi, err := os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("store: stat user dir: %w", err)
		}
		if !isRealDir(fi) {
			continue
		}
		if err := os.Chmod(dir, dirMode); err != nil {
			return fmt.Errorf("store: chmod user dir: %w", err)
		}
		names := make([]string, 0, len(knownFiles)+1)
		for _, f := range knownFiles {
			names = append(names, string(f))
		}
		names = append(names, lockName)
		for _, name := range names {
			p := filepath.Join(dir, name)
			fi, err := os.Lstat(p)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("store: stat %s: %w", name, err)
			}
			if !isRealFile(fi) {
				continue
			}
			if err := os.Chmod(p, fileMode); err != nil {
				return fmt.Errorf("store: chmod %s: %w", name, err)
			}
		}
	}
	return nil
}

// Read 返回已知文件的原始内容。文件不存在不算错误，此时 found=false。
func (s *Store) Read(uid string, file File) ([]byte, bool, error) {
	if !file.Valid() {
		return nil, false, fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	dir, err := s.ensureUser(uid)
	if err != nil {
		return nil, false, err
	}
	p := filepath.Join(dir, string(file))
	return readFilePath(p)
}

// Write 在每用户锁内原子替换已知文件。
func (s *Store) Write(uid string, file File, data []byte) error {
	if !file.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	return s.withLock(uid, func(dir string) error {
		return atomicWrite(filepath.Join(dir, string(file)), data)
	})
}

// Quarantine 在每用户锁内把损坏的已知文件改名到 .bad-<时间戳>，
// 保留现场供诊断，并让调用方从空数据继续。文件不存在时返回错误。
func (s *Store) Quarantine(uid string, file File) (string, error) {
	if !file.Valid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	var backup string
	err := s.withLock(uid, func(dir string) error {
		var err error
		backup, err = quarantine(dir, file)
		return err
	})
	return backup, err
}

// ReadJSON 把已知 JSON 文件解码到 dst。文件不存在返回 found=false；文件损坏
// 返回 *CorruptError 并保留原文件，能重建的调用方自行隔离它。
func (s *Store) ReadJSON(uid string, file File, dst any) (bool, error) {
	if dst == nil {
		return false, errors.New("store: nil JSON destination")
	}
	data, found, err := s.Read(uid, file)
	if err != nil || !found {
		return found, err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return true, &CorruptError{File: file, Err: err}
	}
	return true, nil
}

// WriteJSON 序列化 v 并原子写入。
func (s *Store) WriteJSON(uid string, file File, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return s.Write(uid, file, data)
}

// UpdateJSON 在持有每用户锁时读取、修改并原子写回一个 JSON 文件。文件存在时
// 先解码到 dst，再由 fn 原地修改。它是 jobs 等可变文件的安全读改写原语。
func (s *Store) UpdateJSON(uid string, file File, dst any, fn func() error) error {
	if !file.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	if dst == nil {
		return errors.New("store: nil JSON destination")
	}
	if fn == nil {
		return errors.New("store: nil update function")
	}
	return s.withLock(uid, func(dir string) error {
		p := filepath.Join(dir, string(file))
		data, found, err := readFilePath(p)
		if err != nil {
			return err
		}
		if found {
			if err := json.Unmarshal(data, dst); err != nil {
				return &CorruptError{File: file, Err: err}
			}
		}
		if err := fn(); err != nil {
			return err
		}
		out, err := marshalJSON(dst)
		if err != nil {
			return err
		}
		return atomicWrite(p, out)
	})
}

// UpdateFile 在持有每用户锁时读取一个文件的原始字节，由 fn 返回新内容并原子
// 写回。它是 vault.json 这类加密文件的读改写入口，不经过 JSON 编解码。
func (s *Store) UpdateFile(uid string, file File, fn func(old []byte, found bool) ([]byte, error)) error {
	if !file.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	if fn == nil {
		return errors.New("store: nil update function")
	}
	return s.withLock(uid, func(dir string) error {
		p := filepath.Join(dir, string(file))
		old, found, err := readFilePath(p)
		if err != nil {
			return err
		}
		out, err := fn(old, found)
		if err != nil {
			return err
		}
		// nil 表示回调没有产生改动，不落盘，避免把原文件截断为空。
		if out == nil {
			return nil
		}
		return atomicWrite(p, out)
	})
}

// CorruptError 表示文件内容无法解码。
type CorruptError struct {
	File File
	Err  error
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("store: corrupt %s: %v", e.File, e.Err)
}

func (e *CorruptError) Unwrap() error { return e.Err }

// withLock 串行化同一用户的所有写入（以及读改写）。锁是独立的旁路文件，
// 因此数据文件被原子替换后锁仍然有效。
func (s *Store) withLock(uid string, fn func(dir string) error) error {
	dir, err := s.ensureUser(uid)
	if err != nil {
		return err
	}
	lf, err := openLockFile(filepath.Join(dir, lockName))
	if err != nil {
		return fmt.Errorf("store: open lock: %w", err)
	}
	defer lf.Close()
	if err := lockFile(lf); err != nil {
		return fmt.Errorf("store: lock: %w", err)
	}
	defer func() { _ = unlockFile(lf) }()
	return fn(dir)
}

// readFilePath 在 Unix 上以 O_NOFOLLOW 读取一个文件。文件不存在返回
// found=false，其余错误原样返回。
func readFilePath(p string) ([]byte, bool, error) {
	f, err := openReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxFileSize {
		return nil, false, fmt.Errorf("store: file too large: %s", filepath.Base(p))
	}
	return data, true, nil
}

// writeJSONFileLocked 在调用方已持有用户锁时写入一个 JSON 文档。
func writeJSONFileLocked(dir string, file File, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, string(file)), data)
}

func marshalJSON(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("store: marshal JSON: %w", err)
	}
	return append(data, '\n'), nil
}

// quarantine 把损坏文件移到一旁。调用方必须持有用户锁，因此时间戳对该用户
// 的其他写入者唯一。
func quarantine(dir string, file File) (string, error) {
	p := filepath.Join(dir, string(file))
	backup := p + ".bad-" + time.Now().UTC().Format("20060102T150405.000000000Z")
	if err := os.Rename(p, backup); err != nil {
		return "", fmt.Errorf("store: quarantine %s: %w", file, err)
	}
	_ = os.Chmod(backup, fileMode)
	return backup, nil
}

// ensureRealDir 确保 path 是真实目录（不是符号链接），并以 mode 创建。
func ensureRealDir(path string, mode os.FileMode) error {
	if fi, err := os.Lstat(path); err == nil {
		if !isRealDir(fi) {
			return fmt.Errorf("%s is not a real directory", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !isRealDir(fi) {
		return fmt.Errorf("%s is not a real directory", path)
	}
	return nil
}

// checkRealDir 要求 path 存在且是真实目录（不是符号链接）。
func checkRealDir(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !isRealDir(fi) {
		return fmt.Errorf("%s is not a real directory", path)
	}
	return nil
}

func isRealDir(fi os.FileInfo) bool {
	return fi.Mode()&os.ModeSymlink == 0 && fi.IsDir()
}

func isRealFile(fi os.FileInfo) bool {
	return fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular()
}

func isRealDirEntry(e os.DirEntry) bool {
	return e.Type()&os.ModeSymlink == 0 && e.IsDir()
}
