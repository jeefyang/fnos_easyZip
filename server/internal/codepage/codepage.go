// Package codepage 实现「解压后按字节重命名」的编码修复层。
//
// 背景（ADR-0004、SPEC §6.7）：Linux 版 7-Zip 忽略 -mcp，但会把归档中的
// 原始字节原样写到磁盘；因此修复方式为：读取落盘文件名的原始字节 → 判定
// 编码 → 重命名。Go 的 string 本身就是原始字节序列，可直接用于判定与改名。
package codepage

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// Candidate 是一种候选编码。
type Candidate struct {
	Name string
	Code string
}

// Candidates 是七档候选，顺序即平票时的回退序（SPEC §6.7）。
// UTF-8 只表示「不动」，不参与打分。
var Candidates = []Candidate{
	{"utf-8", "65001"},
	{"gb18030", "936"},
	{"big5", "950"},
	{"cp932", "932"},
	{"cp949", "949"},
	{"cp1252", "1252"},
	{"cp437", "437"},
}

// 置信度阈值（SPEC §6.7）。
const (
	AutoFixThreshold = 0.7
	SuspectThreshold = 0.5
)

// 名称长度上限（Linux NAME_MAX）；超长名跳过并记日志。
const maxNameBytes = 255

// sampleLimit 是自动判定的采样上限；改名仍覆盖整棵树。
const sampleLimit = 1000

var aliases = map[string]string{
	"utf8": "utf-8", "utf-8": "utf-8", "65001": "utf-8",
	"gb18030": "gb18030", "gbk": "gb18030", "gb2312": "gb18030",
	"cp936": "gb18030", "936": "gb18030",
	"big5": "big5", "cp950": "big5", "950": "big5",
	"cp932": "cp932", "sjis": "cp932", "shift-jis": "cp932",
	"shift_jis": "cp932", "windows-31j": "cp932", "932": "cp932",
	"cp949": "cp949", "euc-kr": "cp949", "euckr": "cp949",
	"uhc": "cp949", "949": "cp949",
	"cp1252": "cp1252", "windows-1252": "cp1252", "1252": "cp1252",
	"cp437": "cp437", "ibm437": "cp437", "437": "cp437",
}

// Canonical 把用户输入归一为候选名；空串与 auto 都表示自动。
func Canonical(name string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "auto" {
		return "auto", true
	}
	v, ok := aliases[key]
	return v, ok
}

// Supported 报告编码值是否可用（含 auto）。
func Supported(name string) bool {
	_, ok := Canonical(name)
	return ok
}

// Result 是一次编码判定的结果，字段名与 SPEC §9.2 的接口字段对齐。
type Result struct {
	// Encoding 是判定的编码；manual 时为用户所选。
	Encoding string
	// Confidence 是最高候选的得分，manual 时为 1。
	Confidence float64
	// NeedsFix 表示置信度达到自动改名阈值（≥ 0.7）。
	NeedsFix bool
	// Suspected 表示落在「疑似」区间（0.5–0.7），只提示不改名。
	Suspected bool
	// Manual 表示用户手动指定，跳过自动检测。
	Manual bool
	// Sampled 是参与判定的名字数。
	Sampled int
	// Invalid 是非合法 UTF-8 的名字数。
	Invalid int
}

// Analyze 对原始字节名字做编码判定。manual 非空且非 auto 时强制该编码。
// stem 是包名主干（原始字节），只在条目名打分平票时参与联合投票。
func Analyze(names [][]byte, stem []byte, manual string) Result {
	res := Result{Encoding: "utf-8", Confidence: 1, Sampled: len(names)}
	canon, ok := Canonical(manual)
	if !ok {
		canon = "auto"
	}
	for _, raw := range names {
		if !utf8.Valid(raw) {
			res.Invalid++
		}
	}
	if canon != "auto" {
		res.Manual = true
		res.Encoding = canon
		res.Confidence = 1
		res.NeedsFix = canon != "utf-8" && res.Invalid > 0
		return res
	}
	if res.Invalid == 0 {
		return res
	}
	best, score := pickCandidate(names, stem)
	res.Encoding = best
	res.Confidence = score
	res.NeedsFix = score >= AutoFixThreshold
	res.Suspected = !res.NeedsFix && score >= SuspectThreshold
	return res
}

func pickCandidate(names [][]byte, stem []byte) (string, float64) {
	scores := scoreAll(names)
	best := topScore(scores)
	if len(tied(scores, best)) > 1 && len(stem) > 0 && !utf8.Valid(stem) {
		scores = scoreAll(append(names, stem))
		best = topScore(scores)
	}
	// 仍平票时按 Candidates 的顺序取最早者（SPEC §6.7 的回退序）。
	for _, c := range Candidates {
		if c.Name == "utf-8" {
			continue
		}
		if scores[c.Name] == best {
			return c.Name, best
		}
	}
	return "gb18030", best
}

func scoreAll(names [][]byte) map[string]float64 {
	scores := make(map[string]float64, len(Candidates)-1)
	for _, c := range Candidates {
		if c.Name == "utf-8" {
			continue
		}
		scores[c.Name] = scoreCandidate(names, c.Name)
	}
	return scores
}

func topScore(scores map[string]float64) float64 {
	best := -1.0
	for _, v := range scores {
		if v > best {
			best = v
		}
	}
	return best
}

func tied(scores map[string]float64, best float64) []string {
	var out []string
	for _, c := range Candidates {
		if c.Name == "utf-8" {
			continue
		}
		if scores[c.Name] == best {
			out = append(out, c.Name)
		}
	}
	return out
}

// scoreCandidate 用「解码后是否为合理文本」给候选编码打分（0..1）。
// 合法 UTF-8 的名字不参与：它们一律不动（SPEC §6.7）。
func scoreCandidate(names [][]byte, enc string) float64 {
	good, total := 0, 0
	for _, raw := range names {
		if utf8.Valid(raw) {
			continue
		}
		decoded, err := Decode(string(raw), enc)
		if err != nil {
			total++
			continue
		}
		for _, r := range decoded {
			total++
			if isPlausible(r) {
				good++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return float64(good) / float64(total)
}

// isPlausible 排除替换字符、控制字符与私用区，只认常见书写系统的字符。
func isPlausible(r rune) bool {
	if r == utf8.RuneError {
		return false
	}
	if r < 0x20 && r != '\t' {
		return false
	}
	if r >= 0xE000 && r <= 0xF8FF {
		return false
	}
	if unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		unicode.Is(unicode.Latin, r) ||
		unicode.Is(unicode.Digit, r) ||
		unicode.Is(unicode.Punct, r) ||
		unicode.Is(unicode.Space, r) {
		return true
	}
	return false
}

// Decode 用指定编码把原始字节解码为 UTF-8 字符串。
func Decode(raw, enc string) (string, error) {
	canon, ok := Canonical(enc)
	if !ok {
		return "", fmt.Errorf("unsupported codepage: %s", enc)
	}
	if canon == "auto" || canon == "utf-8" {
		return raw, nil
	}
	dec, ok := decoderFor(canon)
	if !ok {
		return "", fmt.Errorf("unsupported codepage: %s", enc)
	}
	out, _, err := transform.String(dec, raw)
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(out, utf8.RuneError) {
		return "", fmt.Errorf("codepage %s cannot decode %q", canon, raw)
	}
	return out, nil
}

func decoderFor(enc string) (*encoding.Decoder, bool) {
	switch enc {
	case "gb18030":
		return simplifiedchinese.GB18030.NewDecoder(), true
	case "big5":
		return traditionalchinese.Big5.NewDecoder(), true
	case "cp932":
		return japanese.ShiftJIS.NewDecoder(), true
	case "cp949":
		return korean.EUCKR.NewDecoder(), true
	case "cp1252":
		return charmap.Windows1252.NewDecoder(), true
	case "cp437":
		return charmap.CodePage437.NewDecoder(), true
	default:
		return nil, false
	}
}

// DisplayName 返回可展示的 UTF-8 名字。enc 为空或解码失败时保留原始字节
// （不写替换字符，SPEC §6.7）。
func DisplayName(raw []byte, enc string) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	if enc == "" || enc == "auto" || enc == "utf-8" {
		return string(raw)
	}
	if s, err := Decode(string(raw), enc); err == nil {
		return s
	}
	return string(raw)
}

// Rename 描述一次重命名。
type Rename struct {
	From string
	To   string
}

// FixReport 是一次目录级编码修复的结果。
type FixReport struct {
	Result
	Planned int
	Applied int
	Skipped int
	Failed  int
}

// Plan 是一次目录级重识别（dry-run）的结果，不改动磁盘。
type Plan struct {
	Result
	// Total 是待改名条目总数；Items 只取前 limit 条。
	Total   int
	Skipped int
	Items   []Rename
}

// ScanDir 扫描已解压目录，给出按 manual（或自动检测）重命名后的计划。
// 与 FixDir 使用同一套判定与排序，但不执行 rename，供补救入口 dry-run。
func ScanDir(root string, stem []byte, manual string, limit int) (Plan, error) {
	var plan Plan
	paths, names, err := scanPaths(root)
	if err != nil {
		return plan, err
	}
	plan.Result = Analyze(names, stem, manual)
	if !plan.Result.Manual && !plan.Result.NeedsFix {
		return plan, nil
	}
	all, skipped := planRenames(paths, plan.Result.Encoding)
	plan.Skipped = skipped
	plan.Total = len(all)
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	plan.Items = all
	return plan, nil
}

// scanPaths 遍历 root，收集全部路径与用于打分的非法 UTF-8 名字样本。
func scanPaths(root string) ([]string, [][]byte, error) {
	var names [][]byte
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// 读不到的子项不阻止其余项修复；深度遍历失败由调用方决定是否告警。
			slog.Warn("编码修复遍历失败", "path", encodeForLog(path), "err", walkErr)
			return nil
		}
		if path == root {
			return nil
		}
		paths = append(paths, path)
		// 只采样非合法 UTF-8 的名字：合法名不参与打分（SPEC §6.7），
		// 先收集它们会挤占采样名额、让判定看不到乱码项。
		if name := []byte(d.Name()); !utf8.Valid(name) && len(names) < sampleLimit {
			names = append(names, name)
		}
		return nil
	})
	return paths, names, err
}

// FixDir 扫描已解压目录，按判定出的编码重命名非法 UTF-8 的名字。
// manual 非空且非 auto 时强制该编码。改名失败、超长名与目标同名都跳过并
// 记日志，不中断解压（SPEC §6.7）；返回值里的计数供任务层记告警与日志。
func FixDir(root string, stem []byte, manual string) (FixReport, error) {
	var report FixReport
	paths, names, err := scanPaths(root)
	if err != nil {
		return report, err
	}
	report.Result = Analyze(names, stem, manual)
	if !report.Result.Manual && !report.Result.NeedsFix {
		// 疑似区间只提示，< 0.5 视为正常，两者都不改名。
		return report, nil
	}
	plan, skipped := planRenames(paths, report.Result.Encoding)
	report.Planned = len(plan)
	report.Skipped = skipped
	report.Applied, report.Failed = applyRenames(plan, report.Result.Encoding)
	return report, nil
}

// planRenames 把文件系统路径转换成重命名计划，深→浅排序，保证先改子项
// 再改父目录。
func planRenames(paths []string, enc string) ([]Rename, int) {
	plan := make([]Rename, 0, len(paths))
	skipped := 0
	for _, path := range paths {
		base := filepath.Base(path)
		if utf8.ValidString(base) {
			continue
		}
		decoded, err := Decode(base, enc)
		if err != nil {
			slog.Warn("文件名无法按所选编码解码，保留原始字节",
				"encoding", enc, "nameBase64", base64.StdEncoding.EncodeToString([]byte(base)))
			skipped++
			continue
		}
		decoded = sanitize(decoded)
		if decoded == "" || decoded == base {
			skipped++
			continue
		}
		if len(decoded) > maxNameBytes {
			slog.Warn("文件名编码修复后超长，跳过",
				"encoding", enc, "nameBase64", base64.StdEncoding.EncodeToString([]byte(base)), "bytes", len(decoded))
			skipped++
			continue
		}
		plan = append(plan, Rename{From: path, To: filepath.Join(filepath.Dir(path), decoded)})
	}
	sort.SliceStable(plan, func(i, j int) bool {
		di, dj := pathDepth(plan[i].From), pathDepth(plan[j].From)
		if di != dj {
			return di > dj
		}
		return len(plan[i].From) > len(plan[j].From)
	})
	return plan, skipped
}

func pathDepth(path string) int {
	return strings.Count(filepath.Clean(path), string(filepath.Separator))
}

// applyRenames 执行计划。重命名冲突按 SPEC §6.8 加 (2)、(3)… 序号，不覆盖；
// 源不存在时跳过，单个失败继续。
func applyRenames(plan []Rename, enc string) (applied, failed int) {
	for _, r := range plan {
		if _, err := os.Lstat(r.From); err != nil {
			continue
		}
		to, ok := uniqueTarget(r.To)
		if !ok {
			slog.Warn("文件名编码修复无法确定目标名，跳过",
				"encoding", enc, "fromBase64", encodeForLog(r.From), "to", filepath.Base(r.To))
			failed++
			continue
		}
		if err := os.Rename(r.From, to); err != nil {
			slog.Warn("文件名编码修复失败",
				"encoding", enc, "fromBase64", encodeForLog(r.From), "to", filepath.Base(to), "err", err)
			failed++
			continue
		}
		// 映射日志按 SPEC §6.7 不脱敏：原始字节以 base64 呈现。
		slog.Info("文件名编码修复",
			"encoding", enc,
			"fromBase64", encodeForLog(r.From),
			"to", filepath.Base(to))
		applied++
	}
	return applied, failed
}

// uniqueTarget 在目标已存在时按 X (2)、X (3) 递增，与落位规则一致。
func uniqueTarget(to string) (string, bool) {
	dir, base := filepath.Split(to)
	for i := 0; i < 10000; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s (%d)", base, i+1)
		}
		candidate := filepath.Join(dir, name)
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, true
		} else if err != nil {
			return "", false
		}
	}
	return "", false
}

func encodeForLog(path string) string {
	return base64.StdEncoding.EncodeToString([]byte(filepath.Base(path)))
}

func sanitize(s string) string {
	s = strings.TrimSpace(s)
	s = strings.NewReplacer("/", "_", "\\", "_", "\x00", "").Replace(s)
	if s == "." || s == ".." {
		return ""
	}
	return s
}

// DisplayEncoding 返回用于展示解码的编码；UTF-8 或低于疑似阈值时返回空，
// 表示保留原始字节（只有 ≥0.5 才给出猜测名）。
func DisplayEncoding(enc string, confidence float64) string {
	if enc == "" || enc == "utf-8" || confidence < SuspectThreshold {
		return ""
	}
	return enc
}
