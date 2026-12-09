package engine

import (
	"testing"
	"time"

	"easyzip/internal/apperr"
)

func TestArchiveFormat(t *testing.T) {
	cases := map[string]string{
		"a.7z":        "7z",
		"a.7z.001":    "7z",
		"a.zip.001":   "zip",
		"a.001":       "001",
		"a.z01":       "zip",
		"a.zip.z01":   "zip",
		"a.rar":       "rar",
		"a.rar.r00":   "rar",
		"a.part1.rar": "rar",
		"a.tar.gz":    "tar.gz",
		"a.tgz":       "tar.gz",
		"a.tar.bz2":   "tar.bz2",
		"a.tbz":       "tar.bz2",
		"a.tar.xz":    "tar.xz",
		"a.txz":       "tar.xz",
		"a.tar.zst":   "tar.zst",
		"a.tzst":      "tar.zst",
		"a.tar.lz4":   "tar.lz4",
		"a.tar":       "tar",
		"a.zipx":      "zip",
		"a.gz":        "gz",
		"a.zst":       "zst",
		"a.lz4":       "lz4",
		"a.br":        "br",
		"a.unknown":   "",
	}
	for name, want := range cases {
		if got := archiveFormat(name); got != want {
			t.Fatalf("%s: got %q want %q", name, got, want)
		}
	}
}

func TestMayBeEncrypted(t *testing.T) {
	cases := map[string]bool{
		"a.7z":        true,
		"a.7z.001":    true,
		"a.zip":       true,
		"a.zip.001":   true,
		"a.rar":       true,
		"a.part1.rar": true,
		"a.001":       true,
		"a.tar.gz":    false,
		"a.tar":       false,
		"a.gz":        false,
		"a.iso":       false,
	}
	for name, want := range cases {
		if got := MayBeEncrypted(name); got != want {
			t.Fatalf("%s: got %v want %v", name, got, want)
		}
	}
}

func TestVolumeBase(t *testing.T) {
	cases := []struct {
		in   string
		base string
		ok   bool
	}{
		{"a.001", "a", true},
		{"a.7z.001", "a.7z", true},
		{"a.z01", "a.zip", true},
		{"a.zip.z01", "a.zip", true},
		{"a.r00", "a.rar", true},
		{"a.rar.r00", "a.rar", true},
		{"a.rar", "a.rar", false},
		{"a.part1.rar", "a.part1.rar", false},
	}
	for _, tc := range cases {
		base, ok := volumeBase(tc.in)
		if base != tc.base || ok != tc.ok {
			t.Fatalf("%s: got (%q,%v) want (%q,%v)", tc.in, base, ok, tc.base, tc.ok)
		}
	}
}

func TestCandidates(t *testing.T) {
	m := NewManager(Paths{SevenZip: "7zz", Unrar: "unrar", Bsdtar: "bsdtar"}, time.Minute)
	if got := m.candidates("a.rar", true)[0].Kind(); got != Kind7zz {
		t.Fatalf("encrypted rar must go 7zz first, got %s", got)
	}
	if got := m.candidates("a.rar", false)[0].Kind(); got != KindUnrar {
		t.Fatalf("plain rar should go unrar first, got %s", got)
	}
	if got := m.candidates("a.tar.zst", false)[0].Kind(); got != KindBsdtar {
		t.Fatalf("tar.zst must go bsdtar, got %s", got)
	}
	if got := m.candidates("a.lz4", false)[0].Kind(); got != KindNative {
		t.Fatalf("lz4 must go native, got %s", got)
	}
	if got := m.candidates("a.7z.001", false)[0].Kind(); got != Kind7zz {
		t.Fatalf("7z volume must go 7zz, got %s", got)
	}
	if got := m.candidates("a.unknown", false); got != nil {
		t.Fatalf("unknown format must have no candidates")
	}
}

func TestListCandidates(t *testing.T) {
	m := NewManager(Paths{SevenZip: "7zz", Unrar: "unrar", Bsdtar: "bsdtar"}, time.Minute)
	if got := m.listCandidates("a.rar")[0].Kind(); got != Kind7zz {
		t.Fatalf("rar list must start with 7zz, got %s", got)
	}
	if got := m.listCandidates("a.tar.zst")[0].Kind(); got != KindBsdtar {
		t.Fatalf("tar.zst list must start with bsdtar, got %s", got)
	}
	nos := NewManager(Paths{Unrar: "unrar"}, time.Minute)
	if got := nos.listCandidates("a.rar")[0].Kind(); got != KindUnrar {
		t.Fatalf("rar list without 7zz must fall back to unrar, got %s", got)
	}
}

func TestRouteDropsUnconfiguredEngines(t *testing.T) {
	m := NewManager(Paths{SevenZip: "7zz"}, time.Minute)
	got, err := m.route("a.zip", []Engine{m.sevenZip(), m.bsdtar(), m.unrar(), m.native()})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind() != Kind7zz || got[1].Kind() != KindNative {
		t.Fatalf("route kept wrong engines: %v", got)
	}
	empty := NewManager(Paths{}, time.Minute)
	if _, err := empty.route("a.zip", []Engine{empty.sevenZip()}); err == nil {
		t.Fatal("no configured engine must fail")
	} else if ae, ok := err.(*apperr.Error); !ok || ae.Code != apperr.CodeEngineMissing {
		t.Fatalf("want ENGINE_MISSING, got %v", err)
	}
	if _, err := m.route("a.unknown", nil); err == nil {
		t.Fatal("unknown format must fail")
	} else if ae, ok := err.(*apperr.Error); !ok || ae.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("want UNSUPPORTED_FORMAT, got %v", err)
	}
}

func TestNativeOutputName(t *testing.T) {
	if got := nativeOutputName("/x/日志.txt.lz4"); got != "日志.txt" {
		t.Fatalf("got %q", got)
	}
	if got := nativeOutputName("/x/plain"); got != "" {
		t.Fatalf("got %q", got)
	}
}
