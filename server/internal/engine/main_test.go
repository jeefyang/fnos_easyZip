package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

// TestMain 兼作外部引擎替身：设置 GO_WANT_HELPER_PROCESS=1 时，
// 测试二进制不跑测试，而是按 EASYZIP_SHIM_MODE 模拟引擎输出。
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		os.Exit(shimMain())
	}
	os.Exit(m.Run())
}

func shimMain() int {
	if rec := os.Getenv("EASYZIP_SHIM_RECORD"); rec != "" {
		b, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(rec, b, 0o600)
	}
	if p := os.Getenv("EASYZIP_SHIM_STDIN"); p != "" {
		b, _ := io.ReadAll(os.Stdin)
		_ = os.WriteFile(p, b, 0o600)
	}
	switch os.Getenv("EASYZIP_SHIM_MODE") {
	case "fail-password":
		fmt.Fprintln(os.Stderr, "ERROR: Wrong password")
		return 2
	case "data-error":
		fmt.Fprintln(os.Stderr, "ERROR: Data Error in encrypted file. Wrong password?")
		return 2
	case "missing-volume":
		fmt.Fprintln(os.Stderr, "ERROR: Cannot find volume")
		return 2
	case "unsupported":
		fmt.Fprintln(os.Stderr, "ERROR: Unsupported Method")
		return 2
	case "progress":
		fmt.Println(" 42% 5 - file.txt")
		fmt.Println("100%")
		return 0
	case "sleep":
		time.Sleep(30 * time.Second)
		return 0
	case "slt":
		fmt.Print(sltSample)
		return 0
	default:
		return 0
	}
}

// sltSample 是 7zz l -slt 的裁剪样本：包含归档自身属性块与三个条目。
const sltSample = `7-Zip (z) 26.03 (x64) : Copyright (c) 1999-2025 Igor Pavlov

Scanning the drive for archives:
1 file, 100 bytes (1 KiB)

Listing archive: a.7z

--
Path = a.7z
Type = 7z
Physical Size = 100
Headers Size = 20
Method = LZMA2

----------
Path = docs
Folder = +
Size = 0
Attributes = D

Path = 报告.txt
Size = 12
Packed Size = 10
Modified = 2026-12-08 10:00:00
Attributes = A
CRC = 1234ABCD

Path = secret.bin
Size = 5
Packed Size = 5
Encrypted = +
`

func newShimManager(t *testing.T, kind, mode string, timeout time.Duration) (*Manager, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	rec := dir + string(os.PathSeparator) + "argv.json"
	stdin := dir + string(os.PathSeparator) + "stdin"
	paths := Paths{}
	switch kind {
	case "7zz":
		paths.SevenZip = exe
	case "unrar":
		paths.Unrar = exe
	case "bsdtar":
		paths.Bsdtar = exe
	}
	m := NewManager(paths, timeout)
	m.extraEnv = []string{
		"GO_WANT_HELPER_PROCESS=1",
		"EASYZIP_SHIM_MODE=" + mode,
		"EASYZIP_SHIM_RECORD=" + rec,
		"EASYZIP_SHIM_STDIN=" + stdin,
	}
	return m, rec, stdin
}
