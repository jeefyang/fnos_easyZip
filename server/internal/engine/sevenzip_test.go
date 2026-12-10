package engine

import (
	"fmt"
	"testing"
)

func TestParseSevenZipSlt(t *testing.T) {
	entries, err := parseSevenZipSlt(sltSample)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("want 3 entries, got %d: %+v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].NameRaw == nil || string(entries[0].NameRaw) != "docs" {
		t.Fatalf("dir entry wrong: %+v", entries[0])
	}
	if string(entries[1].NameRaw) != "报告.txt" || entries[1].Size != 12 || entries[1].PackedSize != 10 {
		t.Fatalf("file entry wrong: %+v", entries[1])
	}
	if entries[1].CRC != "1234ABCD" || entries[1].Modified != "2026-12-08 10:00:00" {
		t.Fatalf("metadata wrong: %+v", entries[1])
	}
	if !entries[2].Encrypted {
		t.Fatalf("encrypted flag missing: %+v", entries[2])
	}
}

func TestParseSevenZipSltWithoutSeparator(t *testing.T) {
	out := "Path = a.7z\nType = 7z\nPhysical Size = 100\n\nPath = x.txt\nSize = 1\n"
	entries, err := parseSevenZipSlt(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || string(entries[0].NameRaw) != "x.txt" {
		t.Fatalf("fallback parse wrong: %+v", entries)
	}
}

func TestSevenZipPUANameRoundTrip(t *testing.T) {
	raw := []byte{0xb0, 0xa1}
	pua := string(rune(0xEF00+int(raw[0]))) + string(rune(0xEF00+int(raw[1]))) + ".txt"
	got := sevenZipName(pua)
	want := append(append([]byte{}, raw...), ".txt"...)
	if string(got) != string(want) {
		t.Fatalf("PUA decode: got %x want %x", got, want)
	}

	entries := []Entry{{NameRaw: got}}
	res := decodeNames(entries, "a.7z")
	if res.NeedsFix != true || res.Encoding != "gb18030" {
		t.Fatalf("detection: %+v", res)
	}
	if res.Entries[0].Name != "啊.txt" {
		t.Fatalf("decoded name: %q", res.Entries[0].Name)
	}
}

func TestSevenZipRawNameKeepsInvalidBytes(t *testing.T) {
	// 7zz 在无法转码时也可能把原始字节原样写进 -sccUTF-8 输出；按 rune 迭代
	// 会把它们换成 U+FFFD，导致 GBK/Big5 文件名在列表阶段就丢失。
	raw := []byte{0xd6, 0xd0, 0xce, 0xc4, '.', 't', 'x', 't'}
	got := sevenZipName(string(raw))
	if string(got) != string(raw) {
		t.Fatalf("raw name: got %x want %x", got, raw)
	}
	res := decodeNames([]Entry{{NameRaw: got}}, "gbk.zip")
	if !res.NeedsFix || res.Encoding != "gb18030" || res.Entries[0].Name != "中文.txt" {
		t.Fatalf("decode: %+v", res)
	}
}

func TestParseSevenZipSltKeepsArchiveBlockOut(t *testing.T) {
	out := fmt.Sprintf("Listing archive: a.7z\n\n--\nPath = a.7z\nType = 7z\n\n----------\nPath = x\nSize = 2\n")
	entries, err := parseSevenZipSlt(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || string(entries[0].NameRaw) != "x" {
		t.Fatalf("archive block leaked: %+v", entries)
	}
}
