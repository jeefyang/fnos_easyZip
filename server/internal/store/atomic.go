package store

import (
	"fmt"
	"os"
	"path/filepath"
)

// atomicWrite 把 data 写入目标目录内的临时文件，fsync 后 rename 覆盖 path。
// 目标文件从不被原地打开或截断，rename 也不会跟随 path 上的符号链接。
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("store: create temp: %w", err)
	}
	tmp := f.Name()
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		_ = os.Remove(tmp)
	}()

	if err := f.Chmod(fileMode); err != nil {
		return fmt.Errorf("store: chmod temp: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("store: write temp: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("store: sync temp: %w", err)
	}
	if err := f.Close(); err != nil {
		closed = true
		return fmt.Errorf("store: close temp: %w", err)
	}
	closed = true
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("store: rename temp: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("store: sync dir: %w", err)
	}
	return nil
}
