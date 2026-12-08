//go:build windows

package store

// Windows 没有目录 fsync；在开发平台上，rename 本身就是持久化边界。
func syncDir(string) error { return nil }
