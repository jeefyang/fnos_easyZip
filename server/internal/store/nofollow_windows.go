//go:build windows

package store

import "os"

// Windows 没有 O_NOFOLLOW；用户目录是 0700 且锁文件由本应用创建，因此这个
// 回退只限开发平台。
func openReadFile(path string) (*os.File, error) {
	return os.Open(path)
}

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
}
