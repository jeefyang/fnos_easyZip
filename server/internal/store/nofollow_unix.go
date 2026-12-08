//go:build !windows

package store

import (
	"os"
	"syscall"
)

// openReadFile opens an existing file without following a final symlink.
func openReadFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// openLockFile creates or opens the lock file without following a symlink.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, fileMode)
}
