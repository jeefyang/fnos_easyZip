//go:build windows

package store

// Directory fsync is not available on Windows; the rename itself is the
// durability boundary on the development platform.
func syncDir(string) error { return nil }
