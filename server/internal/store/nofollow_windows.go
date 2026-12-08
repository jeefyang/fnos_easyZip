//go:build windows

package store

import "os"

// Windows has no O_NOFOLLOW; the user directory is 0700 and the lock file is
// created by us, so this fallback is limited to the development platform.
func openReadFile(path string) (*os.File, error) {
	return os.Open(path)
}

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
}
