//go:build !windows

package store

import (
	"os"
	"syscall"
)

// openReadFile 打开已有文件，且不跟随末级符号链接。
func openReadFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// openLockFile 创建或打开锁文件，且不跟随符号链接。
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, fileMode)
}
