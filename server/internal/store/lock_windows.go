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

// syscall 包没有暴露 LockFileEx，因此直接调用。偏移 0 处的单字节区间为
// 当前进程锁定这个旁路锁文件。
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
