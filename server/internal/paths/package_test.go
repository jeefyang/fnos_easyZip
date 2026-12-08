package paths

import "testing"

func TestPackageStem(t *testing.T) {
	cases := map[string]string{
		"a.7z.001":       "a",
		"a.zip.001":      "a",
		"a.001":          "a",
		"a.z01":          "a",
		"a.zip.z01":      "a",
		"a.part1.rar":    "a",
		"a.part01.rar":   "a",
		"a.rar.r00":      "a",
		"a.r00":          "a",
		"a.rar":          "a",
		"a.7z":           "a",
		"a.zip":          "a",
		"a.tar.gz":       "a",
		"a.tgz":          "a",
		"a.tar.bz2":      "a",
		"a.tbz":          "a",
		"a.tar.xz":       "a",
		"a.txz":          "a",
		"a.tar.zst":      "a",
		"a.tar.lz4":      "a",
		"a.gz":           "a",
		"a.zst":          "a",
		"a.tar":          "a",
		"notes.txt.gz":   "notes.txt",
		"archive":        "archive",
		"dir/a.7z.002":   "a",
		"a.PART01.RAR":   "a",
		"a.TAR.GZ":       "a",
		"a.7z.001.part2": "a.7z.001.part2",
	}
	for in, want := range cases {
		if got := PackageStem(in); got != want {
			t.Fatalf("PackageStem(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPackageStemPreservesSpaces(t *testing.T) {
	if got := PackageStem("  a.zip"); got != "  a" {
		t.Fatalf("leading spaces should be preserved: %q", got)
	}
	if got := PackageStem("a.zip  "); got != "a.zip  " {
		t.Fatalf("trailing spaces mean no suffix at the end: %q", got)
	}
}
