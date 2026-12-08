//go:build windows

package store

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const lockfileExclusiveLock = 0x00000002

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

// LockFileEx is not exposed by package syscall, so call it directly. The
// one-byte range at offset zero locks the sidecar file for the process.
func lockFile(f *os.File) error {
	var ov syscall.Overlapped
	r1, _, e1 := procLockFileEx.Call(
		f.Fd(),
		lockfileExclusiveLock,
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ov)),
	)
	if r1 == 0 {
		if e1 != nil {
			return e1
		}
		return fmt.Errorf("LockFileEx failed")
	}
	return nil
}

func unlockFile(f *os.File) error {
	var ov syscall.Overlapped
	r1, _, e1 := procUnlockFileEx.Call(
		f.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ov)),
	)
	if r1 == 0 {
		if e1 != nil {
			return e1
		}
		return fmt.Errorf("UnlockFileEx failed")
	}
	return nil
}
