//go:build windows

package authz

import "os"

// Windows 没有 access(2)：文件用只写打开验证，目录用临时文件验证。
func canWrite(p string) bool {
	st, err := os.Stat(p)
	if err != nil {
		return false
	}
	if !st.IsDir() {
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	}
	f, err := os.CreateTemp(p, ".easyzip-acl-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}
