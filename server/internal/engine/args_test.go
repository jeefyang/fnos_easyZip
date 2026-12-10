package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// 解压侧不能出现任何形式的 -p：裸 -p 在 7zz 里等于空密码，会跳过 stdin 提示。
func TestSevenZipExtractNeverCarriesPasswordFlag(t *testing.T) {
	const password = "top-secret"
	args := sevenZipExtractArgs(ExtractRequest{
		Archive:  "/data/a.7z",
		Dest:     "/data/out",
		Password: password,
		Entries:  []string{"dir/file.txt"},
	})
	for _, a := range args {
		if a == "-p" || strings.HasPrefix(a, "-p") {
			t.Fatalf("extract must not carry -p: %v", args)
		}
		if strings.Contains(a, password) {
			t.Fatalf("password appears in argv: %q", a)
		}
	}
	if containsArg(args, "-aos") || containsArg(args, "-aot") {
		t.Fatalf("overwrite mode must be -aou: %v", args)
	}
	if !containsArg(args, "-aou") || !containsArg(args, "-mmt=on") || !containsArg(args, "-bsp1") {
		t.Fatalf("missing required flags: %v", args)
	}
}

func TestDecompressArgsHaveNoPasswordFlag(t *testing.T) {
	checks := map[string][]string{
		"7z list":    sevenZipListArgs("/data/a.zip"),
		"7z test":    sevenZipTestArgs("/data/a.zip", []string{"a.txt"}),
		"unrar list": unrarListArgs("/data/a.rar"),
		"unrar test": unrarTestArgs("/data/a.rar", []string{"a.txt"}),
	}
	for name, args := range checks {
		for _, a := range args {
			if a == "-p" || strings.HasPrefix(a, "-p") {
				t.Fatalf("%s: must not carry -p: %v", name, args)
			}
		}
	}
}

// 归档内以 - 开头的条目名不能被引擎当成开关。
func TestEntriesFollowSwitchTerminator(t *testing.T) {
	cases := map[string][]string{
		"7z test":        sevenZipTestArgs("/data/a.7z", []string{"-psecret"}),
		"7z extract":     sevenZipExtractArgs(ExtractRequest{Archive: "/data/a.7z", Dest: "/out", Entries: []string{"-psecret"}}),
		"unrar test":     unrarTestArgs("/data/a.rar", []string{"-psecret"}),
		"unrar extract":  unrarExtractArgs(ExtractRequest{Archive: "/data/a.rar", Dest: "/out", Entries: []string{"-psecret"}}),
		"bsdtar extract": bsdtarExtractArgs(ExtractRequest{Archive: "/data/a.tar", Dest: "/out", Entries: []string{"-psecret"}}),
	}
	for name, args := range cases {
		idx := -1
		for i, a := range args {
			if a == "--" {
				idx = i
				break
			}
		}
		if idx < 0 || idx+1 >= len(args) {
			t.Fatalf("%s: missing -- before entries: %v", name, args)
		}
		if args[idx+1] != "-psecret" {
			t.Fatalf("%s: entry is not after --: %v", name, args)
		}
	}
}

// unrar 列表在 MSG_ERRONLY 下没有输出，不能带 -idq。
func TestUnrarListKeepsOutput(t *testing.T) {
	args := unrarListArgs("/data/a.rar")
	if containsArg(args, "-idq") {
		t.Fatalf("unrar list must not suppress output: %v", args)
	}
	if len(args) != 2 || args[0] != "lb" || args[1] != "/data/a.rar" {
		t.Fatalf("unexpected unrar list args: %v", args)
	}
}

func TestUnrarDestHasTrailingSeparator(t *testing.T) {
	args := unrarExtractArgs(ExtractRequest{
		Archive:  "/data/a.rar",
		Dest:     "/data/out",
		Password: "pw",
	})
	last := args[len(args)-1]
	if !strings.HasSuffix(last, string(os.PathSeparator)) && !strings.HasSuffix(last, "/") {
		t.Fatalf("unrar dest must end with separator: %q (%v)", last, args)
	}
	for _, a := range args {
		if a == "-p" || strings.HasPrefix(a, "-p") || strings.Contains(a, "pw") {
			t.Fatalf("password must stay out of argv: %v", args)
		}
	}
}

func TestCompressArgs(t *testing.T) {
	off := false
	args, err := sevenZipCompressArgs(CompressRequest{
		Sources:    []string{"a.txt"},
		Dest:       "/data/a.7z",
		Format:     "7z",
		Password:   "pw",
		Level:      9,
		SplitSize:  "100m",
		Method:     "deflate",
		Solid:      &off,
		Dictionary: "64m",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a", "-t7z", "-mx=9", "-p", "-v100m", "-m0=lzma2", "-ms=off", "-md=64m"} {
		if !containsArg(args, want) {
			t.Fatalf("missing %q in %v", want, args)
		}
	}
	for _, a := range args {
		if a == "-mhe=on" {
			t.Fatalf("文件名加密首版不提供: %v", args)
		}
		if strings.Contains(a, "pw") && a != "/data/a.7z" {
			t.Fatalf("password leaked: %q", a)
		}
	}

	zipArgs, err := sevenZipCompressArgs(CompressRequest{
		Sources: []string{"a.txt"}, Dest: "/data/a.zip", Format: "zip", Password: "pw", SplitSize: "1g",
		Method: "lzma2",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-mem=AES256", "-v1g", "-p", "-mm=Deflate"} {
		if !containsArg(zipArgs, want) {
			t.Fatalf("zip missing %q in %v", want, zipArgs)
		}
	}
	if containsArg(zipArgs, "-v1g") == false {
		t.Fatal("zip should keep split")
	}

	gzArgs, err := sevenZipCompressArgs(CompressRequest{
		Sources: []string{"a.txt"}, Dest: "/data/a.gz", Format: "gz", SplitSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	if containsArg(gzArgs, "-v1g") {
		t.Fatalf("非 7z/zip 不应传 -v: %v", gzArgs)
	}

	if _, err := sevenZipCompressArgs(CompressRequest{Format: "rar"}); err == nil {
		t.Fatal("rar write must be unsupported")
	}
	if _, err := sevenZipCompressArgs(CompressRequest{Format: "7z", Method: "bzip2"}); err == nil {
		t.Fatal("unknown method must be rejected")
	}
	if _, err := sevenZipCompressArgs(CompressRequest{Format: "zip", Method: "bzip2"}); err == nil {
		t.Fatal("unknown zip method must be rejected")
	}
}

func TestBsdtarTarCompressFlags(t *testing.T) {
	cases := map[string]string{
		"tar":     "--format=pax",
		"tar.gz":  "-z",
		"tar.bz2": "-j",
		"tar.xz":  "-J",
		"tar.zst": "--zstd",
		"tar.lz4": "--lz4",
	}
	for format, flag := range cases {
		args, err := bsdtarCompressArgs(CompressRequest{
			Sources: []string{"a.txt"},
			Dest:    filepath.Join("/data", "a."+format),
			Format:  format,
			WorkDir: "/data/src",
		})
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		if !containsArg(args, flag) {
			t.Fatalf("%s: missing %q in %v", format, flag, args)
		}
		if !containsArg(args, "-C") || !containsArg(args, "/data/src") {
			t.Fatalf("%s: missing workdir: %v", format, args)
		}
	}
}

// 绝对来源（任务层实际传入的形态）不能在 tar 包里留下完整路径。
func TestBsdtarCompressAbsoluteSourcesUseParentDir(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a", "dir")
	fileB := filepath.Join(base, "b", "file.txt")
	args, err := bsdtarCompressArgs(CompressRequest{
		Sources: []string{dirA, fileB},
		Dest:    filepath.Join(base, "out.tar.zst"),
		Format:  "tar.zst",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-C", filepath.Dir(dirA), "dir", "-C", filepath.Dir(fileB), "file.txt"}
	if strings.Join(args[len(args)-len(want):], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v，期望结尾 %v", args, want)
	}
	if containsArg(args, dirA) || containsArg(args, fileB) {
		t.Fatalf("绝对来源不应原样传给 bsdtar：%v", args)
	}
}
