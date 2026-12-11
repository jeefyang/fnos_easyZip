//go:build !windows

package authz

import (
	"os"
	"syscall"
)

// canWrite 用 access(2) 判断当前进程身份是否有写权限；目录还需要执行位才能创建条目。
func canWrite(p string) bool {
	st, err := os.Stat(p)
	if err != nil {
		return false
	}
	mode := uint32(2) // W_OK
	if st.IsDir() {
		mode |= 1 // X_OK
	}
	return syscall.Access(p, mode) == nil
}
