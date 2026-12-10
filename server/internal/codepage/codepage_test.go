package codepage

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// "测试文件.txt" 的 GBK 字节
var gbkName = string([]byte{0xB2, 0xE2, 0xCA, 0xD4, 0xCE, 0xC4, 0xBC, 0xFE, '.', 't', 'x', 't'})

func encoderFor(t *testing.T, enc string) *encoding.Encoder {
	t.Helper()
	switch enc {
	case "gb18030":
		return simplifiedchinese.GB18030.NewEncoder()
	case "big5":
		return traditionalchinese.Big5.NewEncoder()
	case "cp932":
		return japanese.ShiftJIS.NewEncoder()
	case "cp949":
		return korean.EUCKR.NewEncoder()
	case "cp1252":
		return charmap.Windows1252.NewEncoder()
	case "cp437":
		return charmap.CodePage437.NewEncoder()
	default:
		t.Fatalf("no encoder for %s", enc)
		return nil
	}
}

func encode(t *testing.T, enc, s string) []byte {
	t.Helper()
	out, _, err := transform.String(encoderFor(t, enc), s)
	if err != nil {
		t.Fatalf("encode %q as %s: %v", s, enc, err)
	}
	return []byte(out)
}

func TestDecodeAllCandidates(t *testing.T) {
	cases := []struct {
		enc  string
		name string
	}{
		{"gb18030", "测试文件.txt"},
		{"big5", "測試文件.txt"},
		{"cp932", "テスト.txt"},
		{"cp949", "테스트.txt"},
		{"cp1252", "café.txt"},
		{"cp437", "café.txt"},
	}
	for _, c := range cases {
		raw := encode(t, c.enc, c.name)
		got, err := Decode(string(raw), c.enc)
		if err != nil {
			t.Fatalf("%s decode: %v", c.enc, err)
		}
		if got != c.name {
			t.Errorf("%s decode = %q, want %q", c.enc, got, c.name)
		}
	}
}

// GB18030 四字节区必须用完整解码器，不能按 GBK 截断（SPEC §14.4）。
func TestDecodeGB18030FourByte(t *testing.T) {
	raw := encode(t, "gb18030", "😀.txt")
	if len(raw) < 4 {
		t.Fatalf("GB18030 四字节样本长度 = %d: %x", len(raw), raw)
	}
	got, err := Decode(string(raw), "gb18030")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got != "😀.txt" {
		t.Errorf("decode = %q, want 😀.txt", got)
	}
}

func TestCanonicalAliases(t *testing.T) {
	cases := map[string]string{
		"":             "auto",
		"auto":         "auto",
		"gbk":          "gb18030",
		"936":          "gb18030",
		"GB18030":      "gb18030",
		"big5":         "big5",
		"shift_jis":    "cp932",
		"932":          "cp932",
		"euc-kr":       "cp949",
		"windows-1252": "cp1252",
		"437":          "cp437",
		"utf8":         "utf-8",
	}
	for in, want := range cases {
		got, ok := Canonical(in)
		if !ok || got != want {
			t.Errorf("Canonical(%q) = %q,%v, want %q", in, got, ok, want)
		}
	}
	if _, ok := Canonical("latin1"); ok {
		t.Error("latin1 should be unsupported")
	}
}

func TestAnalyzeUTF8(t *testing.T) {
	det := Analyze([][]byte{[]byte("normal.txt"), []byte("说明.md")}, nil, "")
	if det.NeedsFix || det.Suspected || det.Encoding != "utf-8" {
		t.Errorf("合法 UTF-8 不应需要修复: %+v", det)
	}
}

func TestAnalyzeGB18030(t *testing.T) {
	det := Analyze([][]byte{[]byte("docs"), []byte(gbkName)}, nil, "")
	if !det.NeedsFix {
		t.Errorf("含非法 UTF-8 字节应判定需要修复: %+v", det)
	}
	if det.Encoding != "gb18030" {
		t.Errorf("候选编码 = %s，期望 gb18030: %+v", det.Encoding, det)
	}
}

func TestAnalyzeManualForcesEncoding(t *testing.T) {
	det := Analyze([][]byte{[]byte(gbkName)}, nil, "cp932")
	if !det.Manual || det.Encoding != "cp932" {
		t.Fatalf("manual result: %+v", det)
	}
	if !det.NeedsFix || det.Confidence != 1 {
		t.Fatalf("manual invalid name should need fix: %+v", det)
	}
	clean := Analyze([][]byte{[]byte("plain.txt")}, nil, "utf-8")
	if clean.NeedsFix || !clean.Manual || clean.Encoding != "utf-8" {
		t.Fatalf("manual utf-8 should leave names alone: %+v", clean)
	}
}

func TestPlanRenamesUsesRawBytesAndDepth(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator), "tmp", "out")
	sub := filepath.Join(dir, gbkName)
	child := filepath.Join(sub, "ok.txt")
	plan, skipped := planRenames([]string{dir, sub, child}, "gb18030")
	if skipped != 0 || len(plan) != 1 {
		t.Fatalf("plan = %+v skipped=%d, want one directory rename", plan, skipped)
	}
	if got := filepath.Base(plan[0].To); got != "测试文件.txt" {
		t.Errorf("target = %q, want 测试文件.txt", got)
	}
	if plan[0].From != sub {
		t.Errorf("from = %q, want %q", plan[0].From, sub)
	}
}

func TestSanitize(t *testing.T) {
	if got := sanitize(" 测试/文件\\名\x00.txt "); got != "测试_文件_名.txt" {
		t.Errorf("sanitize = %q", got)
	}
	if got := sanitize("."); got != "" {
		t.Errorf("dot should be rejected, got %q", got)
	}
	if got := sanitize(".."); got != "" {
		t.Errorf("dotdot should be rejected, got %q", got)
	}
}

func TestPlanRenamesSkipsTooLong(t *testing.T) {
	long := strings.Repeat("啊", 100)
	raw := string(encode(t, "gb18030", long))
	if utf8.ValidString(raw) {
		t.Fatal("fixture should be invalid UTF-8")
	}
	root := filepath.Join(string(filepath.Separator), "tmp")
	plan, skipped := planRenames([]string{filepath.Join(root, raw)}, "gb18030")
	if len(plan) != 0 || skipped != 1 {
		t.Fatalf("plan = %+v skipped=%d, want long name skipped", plan, skipped)
	}
}

func TestDisplayName(t *testing.T) {
	if got := DisplayName([]byte("plain.txt"), "gb18030"); got != "plain.txt" {
		t.Errorf("valid UTF-8 display = %q", got)
	}
	if got := DisplayName([]byte(gbkName), "gb18030"); got != "测试文件.txt" {
		t.Errorf("decoded display = %q", got)
	}
	if got := DisplayName([]byte(gbkName), ""); got != gbkName {
		t.Errorf("raw display = %q, want original bytes", got)
	}
}

func TestFixDirRenamesRawNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节；该用例在 Linux 上有意义")
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(sub, gbkName)
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := FixDir(dir, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !report.NeedsFix || report.Applied != 1 {
		t.Fatalf("report = %+v", report)
	}
	if _, err := os.Stat(filepath.Join(sub, "测试文件.txt")); err != nil {
		t.Errorf("重命名后应存在正确文件名: %v", err)
	}
}

func TestApplyRenamesAddsSuffixOnConflict(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "raw")
	to := filepath.Join(dir, "decoded.txt")
	for _, p := range []string{from, to} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	applied, failed := applyRenames([]Rename{{From: from, To: to}}, "utf-8")
	if applied != 1 || failed != 0 {
		t.Fatalf("applied=%d failed=%d", applied, failed)
	}
	if _, err := os.Stat(filepath.Join(dir, "decoded.txt (2)")); err != nil {
		t.Fatalf("conflict should add suffix: %v", err)
	}
}

func TestAnalyzeManualBig5AndCP932(t *testing.T) {
	cases := []struct{ enc, name string }{
		{"big5", "測試文件.txt"},
		{"cp932", "テスト.txt"},
	}
	for _, c := range cases {
		raw := encode(t, c.enc, c.name)
		det := Analyze([][]byte{raw}, nil, c.enc)
		if !det.Manual || det.Encoding != c.enc || !det.NeedsFix {
			t.Errorf("manual %s = %+v", c.enc, det)
		}
		if got := DisplayName(raw, det.Encoding); got != c.name {
			t.Errorf("manual display %s = %q, want %q", c.enc, got, c.name)
		}
	}
}

func TestAnalyzeSuspectedBand(t *testing.T) {
	// 一个字节可解、一个控制字节不可解：最高分落在 0.5–0.7，只提示不动手。
	det := Analyze([][]byte{{0x81, 0x1F}}, nil, "")
	if det.NeedsFix || !det.Suspected || det.Confidence < SuspectThreshold || det.Confidence >= AutoFixThreshold {
		t.Fatalf("suspected result = %+v", det)
	}
}

func TestAnalyzeBig5AutoFix(t *testing.T) {
	// 单个 Big5 名在 GB18030 下也能全解码（同分），多个名联合投票才能区分；
	// 这是 SPEC §6.7 规定的平票规则。
	names := []string{"測試文件.txt", "繁體中文.doc", "資料夾/"}
	var raws [][]byte
	for _, n := range names {
		raws = append(raws, encode(t, "big5", n))
	}
	det := Analyze(raws, []byte("archive"), "")
	if det.Encoding != "big5" || !det.NeedsFix || det.Manual {
		t.Fatalf("big5 auto detection = %+v", det)
	}
}

func TestAnalyzeCP932AutoFix(t *testing.T) {
	// 半角片假名单独成字节（0xB1）在 GB18030/Big5/CP949 下解不开，
	// CP932 可正确解码，因此能自动判定。
	raw := []byte{0xB1, 0x20, '.', 't', 'x', 't'}
	det := Analyze([][]byte{raw}, nil, "")
	if det.Encoding != "cp932" || !det.NeedsFix {
		t.Fatalf("cp932 auto detection = %+v", det)
	}
	if got := DisplayName(raw, det.Encoding); got != "ｱ .txt" {
		t.Fatalf("display = %q", got)
	}
}

func TestScanDirDryRunPlansWithoutRenaming(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	dir := t.TempDir()
	rawFiles := []string{
		gbkName,
		string(encode(t, "gb18030", "第二个文件.txt")),
		string(encode(t, "gb18030", "第三个文件.txt")),
	}
	for _, name := range rawFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := ScanDir(dir, []byte("包名"), "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NeedsFix || plan.Encoding != "gb18030" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Total != 3 || len(plan.Items) != 2 {
		t.Fatalf("total=%d items=%d", plan.Total, len(plan.Items))
	}
	for _, name := range rawFiles {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("dry-run 不应改名 %q: %v", name, err)
		}
	}

	report, err := FixDir(dir, []byte("包名"), plan.Encoding)
	if err != nil {
		t.Fatal(err)
	}
	if report.Applied != 3 || report.Failed != 0 {
		t.Fatalf("fix report = %+v", report)
	}
	for _, name := range []string{"测试文件.txt", "第二个文件.txt", "第三个文件.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("应已改名 %q: %v", name, err)
		}
	}
}

func TestScanDirManualAllowsSuspected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	dir := t.TempDir()
	raw := []byte{0x81, 0x1F}
	if err := os.WriteFile(filepath.Join(dir, string(raw)), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	auto, err := ScanDir(dir, nil, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if auto.NeedsFix || !auto.Suspected || auto.Total != 0 || len(auto.Items) != 0 {
		t.Fatalf("auto plan = %+v", auto)
	}
	manual, err := ScanDir(dir, nil, "cp437", 200)
	if err != nil {
		t.Fatal(err)
	}
	if !manual.Manual || !manual.NeedsFix || manual.Total != 1 || len(manual.Items) != 1 {
		t.Fatalf("manual plan = %+v", manual)
	}
}

func TestScanDirCleanTree(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "正常.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := ScanDir(dir, nil, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NeedsFix || plan.Suspected || plan.Invalid != 0 || plan.Total != 0 {
		t.Fatalf("clean plan = %+v", plan)
	}
}
