//go:build !unix && !windows

package extract

import "os"

func fileIdentity(string, os.FileInfo) (dev, ino uint64, ok bool) {
	return 0, 0, false
}
