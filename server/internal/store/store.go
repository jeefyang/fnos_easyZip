// Package store owns easyzip's private per-user files.
//
// All data lives under <root>/users/<uid>/ with 0700 directories and 0600
// files. Writes are serialized with a per-user advisory lock and replace the
// target atomically, so a reader never sees a half-written JSON document.
//
// UID validation is deliberately strict: only 1-10 decimal digits are
// accepted, matching the trusted identity header (auth §6.2). The UID is a
// path component and must never come from a request body or query.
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

	// maxFileSize is a guard against a corrupted or maliciously grown file;
	// the real files are small (prefs, archive-meta, vault, jobs shard).
	maxFileSize = 64 << 20

	lockName = ".lock"
)

var uidPattern = regexp.MustCompile(`^[0-9]{1,10}$`)

// ErrInvalidUID means the uid cannot safely be used as a directory name.
var ErrInvalidUID = errors.New("store: invalid uid")

// ErrInvalidFile means the file name is not one of the known per-user files.
var ErrInvalidFile = errors.New("store: invalid file")

// File is a file owned by the storage layer. The closed set prevents path
// traversal when callers pass a name through from another package.
type File string

const (
	FilePrefs       File = "prefs.json"
	FileArchiveMeta File = "archive-meta.json"
	FileVault       File = "vault.json"
	FileJobs        File = "jobs.json"
	FileVaultKey    File = "vault.key"
)

// Valid reports whether f is a known per-user file.
func (f File) Valid() bool {
	switch f {
	case FilePrefs, FileArchiveMeta, FileVault, FileJobs, FileVaultKey:
		return true
	default:
		return false
	}
}

var knownFiles = []File{FilePrefs, FileArchiveMeta, FileVault, FileJobs, FileVaultKey}

// Store is the root of all private user data.
type Store struct {
	root  string
	users string
}

// New opens (and creates if needed) the storage root. It also repairs existing
// user directories to 0700, which is the startup correction required by the
// spec for upgrade scenarios.
func New(root string) (*Store, error) {
	if root == "" {
		return nil, errors.New("store: empty root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store: resolve root: %w", err)
	}
	if fi, err := os.Lstat(abs); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("store: root is a symlink")
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("store: root is not a directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: stat root: %w", err)
	}
	if err := os.MkdirAll(abs, dirMode); err != nil {
		return nil, fmt.Errorf("store: create root: %w", err)
	}
	if err := os.Chmod(abs, dirMode); err != nil {
		return nil, fmt.Errorf("store: chmod root: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("store: eval root: %w", err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("store: stat root: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("store: root is not a directory")
	}

	s := &Store{root: real, users: filepath.Join(real, "users")}
	if fi, err := os.Lstat(s.users); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return nil, fmt.Errorf("store: users dir is not a real directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: stat users dir: %w", err)
	}
	if err := os.MkdirAll(s.users, dirMode); err != nil {
		return nil, fmt.Errorf("store: create users dir: %w", err)
	}
	if err := os.Chmod(s.users, dirMode); err != nil {
		return nil, fmt.Errorf("store: chmod users dir: %w", err)
	}
	if fi, err := os.Lstat(s.users); err != nil {
		return nil, fmt.Errorf("store: stat users dir: %w", err)
	} else if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, fmt.Errorf("store: users dir is not a real directory")
	}
	if err := s.Repair(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root returns the resolved storage root.
func (s *Store) Root() string { return s.root }

// UserDir returns the user's private directory, creating it if needed.
func (s *Store) UserDir(uid string) (string, error) {
	return s.ensureUser(uid)
}

// ensureUser validates the uid, creates the directory, and returns its real
// path. It rejects symlinks in the users directory and at the user directory
// itself.
func (s *Store) ensureUser(uid string) (string, error) {
	if !uidPattern.MatchString(uid) {
		return "", fmt.Errorf("%w: %q", ErrInvalidUID, uid)
	}
	if fi, err := os.Lstat(s.users); err != nil {
		return "", fmt.Errorf("store: stat users dir: %w", err)
	} else if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", fmt.Errorf("store: users dir is not a real directory")
	}

	dir := filepath.Join(s.users, uid)
	// Mkdir is the create race: another writer may create the same directory
	// between our check and our call. EEXIST is fine; Lstat below verifies what
	// actually landed there and rejects a symlink or non-directory.
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("store: create user dir: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("store: stat user dir: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("store: user %q is a symlink", uid)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("store: user %q is not a directory", uid)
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

// Repair enforces 0700 on existing user directories and 0600 on the known
// files. Symlinks are left untouched and are never followed.
func (s *Store) Repair() error {
	if err := os.Chmod(s.users, dirMode); err != nil {
		return fmt.Errorf("store: chmod users dir: %w", err)
	}
	entries, err := os.ReadDir(s.users)
	if err != nil {
		return fmt.Errorf("store: read users dir: %w", err)
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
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
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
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
			if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
				continue
			}
			if err := os.Chmod(p, fileMode); err != nil {
				return fmt.Errorf("store: chmod %s: %w", name, err)
			}
		}
	}
	return nil
}

// Read returns the raw contents of a known file. A missing file is not an
// error: it returns found=false.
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

// Write atomically replaces a known file under the per-user lock.
func (s *Store) Write(uid string, file File, data []byte) error {
	if !file.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidFile, file)
	}
	return s.withLock(uid, func(dir string) error {
		return atomicWrite(filepath.Join(dir, string(file)), data)
	})
}

// ReadJSON decodes a known JSON file into dst. A missing file returns
// found=false. A corrupt file returns a *CorruptError and is left in place;
// callers that can rebuild the file should quarantine it themselves.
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

// WriteJSON marshals v and atomically writes it.
func (s *Store) WriteJSON(uid string, file File, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return s.Write(uid, file, data)
}

// UpdateJSON holds the per-user lock while reading, mutating, and atomically
// writing a JSON file. dst is decoded if the file exists; fn mutates it. This
// is the safe read-modify-write primitive for jobs and other mutable files.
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

// CorruptError reports a file whose contents could not be decoded.
type CorruptError struct {
	File File
	Err  error
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("store: corrupt %s: %v", e.File, e.Err)
}

func (e *CorruptError) Unwrap() error { return e.Err }

// withLock serializes all writes (and read-modify-write operations) for one
// user. The lock is a sidecar file so it survives atomic replacement of the
// actual data file.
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

// readFilePath reads one file with O_NOFOLLOW on Unix. Missing is reported as
// found=false; all other errors are returned.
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

// writeJSONFileLocked writes a JSON document while the caller already holds
// the user lock.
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

// quarantine moves a corrupt file aside. The caller must hold the user lock,
// so the timestamp is unique against other writers for this user.
func quarantine(dir string, file File) (string, error) {
	p := filepath.Join(dir, string(file))
	backup := p + ".bad-" + time.Now().UTC().Format("20060102T150405.000000000Z")
	if err := os.Rename(p, backup); err != nil {
		return "", fmt.Errorf("store: quarantine %s: %w", file, err)
	}
	_ = os.Chmod(backup, fileMode)
	return backup, nil
}
