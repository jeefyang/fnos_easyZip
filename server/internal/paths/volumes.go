package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// VolumeInfo 描述一个分卷包的序列信息。
//
// Members 按卷序排列，只包含目录中实际存在的文件；First 在首卷缺失时
// 仍返回「应有的首卷名」，调用方据此区分缺首卷。
type VolumeInfo struct {
	IsVolume bool     `json:"isVolume"`
	First    string   `json:"first,omitempty"`
	Members  []string `json:"members,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	Total    int      `json:"total,omitempty"`
}

// dirFiles 是一次 os.ReadDir 得到的「同目录文件名集合」。
// 用内存集合替代逐卷 os.Stat：单次扫描 1 万个候选编号时，
// 系统调用次数从 1 万次降到 1 次读目录，批量扫描大目录时差距尤其明显。
// 键统一小写、值保留真实大小写：WinRAR 可能生成 .Z01/.RAR 大写卷名，
// Linux 文件系统区分大小写，首卷名必须回填真实大小写，否则批量页会误跳过首卷。
type dirFiles map[string]string

func readDirFiles(dir string) dirFiles {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	m := make(dirFiles, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m[strings.ToLower(e.Name())] = e.Name()
	}
	return m
}

func (m dirFiles) has(name string) bool {
	if m == nil {
		return false
	}
	_, ok := m[strings.ToLower(name)]
	return ok
}

// actual 返回 name 在目录中的真实大小写文件名；不存在返回空串。
func (m dirFiles) actual(name string) string {
	if m == nil {
		return ""
	}
	return m[strings.ToLower(name)]
}

var (
	numericVolRe = regexp.MustCompile(`(?i)^(.*)\.(\d{3})$`)
	zVolRe       = regexp.MustCompile(`(?i)^(.*)\.z(\d{2})$`)
	partVolRe    = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.(rar|7z)$`)
	zipHeadRe    = regexp.MustCompile(`(?i)^(.*)\.zip$`)
	rarTailRe    = regexp.MustCompile(`(?i)^(.+)\.r(\d{2})$`)
)

// VolumeNumber 返回分卷文件名中的编号（.001/.z01/.r00/.part01）；
// 识别不了时返回文件名本身。
func VolumeNumber(name string) string {
	base := filepath.Base(name)
	for _, re := range []*regexp.Regexp{partVolRe, zVolRe, rarTailRe, numericVolRe} {
		if m := re.FindStringSubmatch(base); m != nil {
			return m[2]
		}
	}
	return base
}

// AnalyzeVolumes 分析一个文件是否属于分卷包，并检查同目录下是否有缺口。
//
// 支持：name.001/.002、name.z01/.z02、name.part1.rar/.part2.rar、name.rar + name.r00
// 返回 Missing 为「缺失的卷文件名」（只检测缺口，不断言末卷）。
func AnalyzeVolumes(path string) VolumeInfo {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	files := readDirFiles(dir)
	if files == nil {
		// 目录不可读时无法判断序列，保持「非分卷」，避免把当前文件自身误报为缺失卷
		return VolumeInfo{}
	}

	// 通用数字分卷 .001/.002
	if m := numericVolRe.FindStringSubmatch(base); m != nil {
		prefix := m[1]
		return scanSequence(files, prefix, ".%0*d", 1, startIndexFromName(m[2]), 3)
	}
	// WinRAR 标准 .z01/.z02
	if m := zVolRe.FindStringSubmatch(base); m != nil {
		prefix := m[1]
		return scanSequence(files, prefix, ".z%0*d", 1, atoi(m[2]), 2)
	}
	// .part1.rar / .part01.rar
	if m := partVolRe.FindStringSubmatch(base); m != nil {
		prefix := m[1] + ".part"
		ext := "." + m[3]
		width := len(m[2])
		if width < 1 {
			width = 1
		}
		return scanSequence(files, prefix, "%0*d"+ext, 1, atoi(m[2]), width)
	}
	// 旧式 .rar + .r00/.r01
	if strings.HasSuffix(strings.ToLower(base), ".rar") {
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if v := scanRarClassic(files, stem); v.IsVolume {
			return v
		}
	}
	// WinRAR 标准分卷：data.zip + data.z01/data.z02（首卷必须是 .zip）
	if m := zipHeadRe.FindStringSubmatch(base); m != nil {
		stem := m[1]
		if files.has(stem + ".z01") {
			info := scanSequence(files, stem, ".z%0*d", 1, 1, 2)
			info.IsVolume = true
			info.First = base // 7-Zip 可直接打开 .zip；.z01 是内部第 1 部分
			info.Members = append([]string{base}, info.Members...)
			info.Total++
			return info
		}
	}
	return VolumeInfo{}
}

// ResolveVolumeGroup 解析一个可能的分卷成员，返回从首卷开始、按卷序排列的
// 现有成员。它比 AnalyzeVolumes 多做两件事：
//   - 选中 .z01/.z02 时回填同名的 .zip/.7z/.rar 头卷作为首卷；
//   - 选中 .r00/.r01 时回填同名的 .rar 头卷。
//
// 首卷不在场时 First 仍返回应有的文件名，由调用方报「缺首卷」。
func ResolveVolumeGroup(path string) VolumeInfo {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	files := readDirFiles(dir)
	if files == nil {
		return VolumeInfo{}
	}

	if m := zVolRe.FindStringSubmatch(base); m != nil {
		prefix := m[1]
		lowerPrefix := strings.ToLower(prefix)
		head := ""
		// a.zip.z01 这类名字里的头卷就是 a.zip 本身；标准 a.z01 则找 a.zip。
		// 族 4 的头卷必须是 .zip，不能拿同名 .7z/.rar 顶上。
		if strings.HasSuffix(lowerPrefix, ".zip") {
			head = files.actual(prefix)
		} else {
			head = files.actual(prefix + ".zip")
		}
		info := scanSequence(files, prefix, ".z%0*d", 1, atoi(m[2]), 2)
		info.IsVolume = true
		if head != "" {
			info.First = head
			info.Members = append([]string{head}, info.Members...)
		} else if strings.HasSuffix(lowerPrefix, ".zip") {
			info.First = prefix
		} else {
			info.First = prefix + ".zip"
		}
		info.Total++ // 头卷（存在或缺失）都算一卷
		return info
	}

	if rarTailRe.MatchString(base) {
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		info := scanRarClassic(files, stem)
		info.IsVolume = true
		if info.First == "" {
			info.First = rarHeadName(stem)
		}
		return info
	}

	// 头卷 + .zNN（WinRAR 旧式）：头卷必须是 .zip；即使 .z01 缺失、只有 .z02，
	// 也要能识别为卷组并记下缺口，而不是当成普通 .zip 单文件。
	if m := zipHeadRe.FindStringSubmatch(base); m != nil {
		stem := m[1]
		if maxZ := maxZIndex(files, stem); maxZ > 0 {
			info := scanSequence(files, stem, ".z%0*d", 1, maxZ, 2)
			info.IsVolume = true
			info.First = base
			info.Members = append([]string{base}, info.Members...)
			info.Total++
			return info
		}
	}

	return AnalyzeVolumes(path)
}

func startIndexFromName(s string) int {
	n := atoi(s)
	if n < 1 {
		n = 1
	}
	return n
}

func isZipHead(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".zip")
}

func maxZIndex(files dirFiles, stem string) int {
	max := 0
	for i := 1; i <= 999; i++ {
		if files.has(fmt.Sprintf("%s.z%02d", stem, i)) {
			max = i
		}
	}
	return max
}

// rarHeadName 返回旧式 RAR 卷的头卷名。stem 可能是 a 或 a.rar。
func rarHeadName(stem string) string {
	if strings.HasSuffix(strings.ToLower(stem), ".rar") {
		return stem
	}
	return stem + ".rar"
}

func atoi(s string) int {
	v, err := strconv.Atoi(strings.TrimLeft(s, "0"))
	if err != nil {
		return 1
	}
	return v
}

// scanSequence 从 start 开始逐卷检查；遇到已存在的最大编号后停止，返回中间缺口。
// files 为同目录文件名集合（见 readDirFiles），全程无系统调用。
func scanSequence(files dirFiles, prefix, format string, start, current, width int) VolumeInfo {
	info := VolumeInfo{IsVolume: true}
	maxSeen := 0
	for i := start; i <= 9999; i++ {
		name := prefix + fmt.Sprintf(format, width, i)
		if files.has(name) {
			maxSeen = i
		}
	}
	if current > maxSeen {
		maxSeen = current
	}
	info.Total = maxSeen
	for i := start; i <= maxSeen; i++ {
		name := prefix + fmt.Sprintf(format, width, i)
		if real := files.actual(name); real != "" {
			info.Members = append(info.Members, real)
		} else {
			info.Missing = append(info.Missing, name)
		}
	}
	if maxSeen >= start {
		first := prefix + fmt.Sprintf(format, width, start)
		if real := files.actual(first); real != "" {
			first = real
		}
		info.First = first
	}
	return info
}

// scanRarClassic 处理 name.rar + name.r00 / name.r01（存在任一 .rNN 才算分卷）。
func scanRarClassic(files dirFiles, stem string) VolumeInfo {
	info := VolumeInfo{}
	hasR00 := false
	for i := 0; i <= 999; i++ {
		name := fmt.Sprintf("%s.r%02d", stem, i)
		if files.has(name) {
			hasR00 = true
			break
		}
	}
	if !hasR00 {
		return info
	}
	info.IsVolume = true
	info.First = rarHeadName(stem)
	if real := files.actual(info.First); real != "" {
		info.First = real
		info.Members = append(info.Members, real)
	}
	maxSeen := -1
	for i := 0; i <= 999; i++ {
		name := fmt.Sprintf("%s.r%02d", stem, i)
		if files.has(name) {
			maxSeen = i
		}
	}
	for i := 0; i <= maxSeen; i++ {
		name := fmt.Sprintf("%s.r%02d", stem, i)
		if real := files.actual(name); real != "" {
			info.Members = append(info.Members, real)
		} else {
			info.Missing = append(info.Missing, name)
		}
	}
	info.Total = maxSeen + 2 // .rar 自身算一卷
	return info
}

// Z01ForZipHead 若 path 是 data.zip 且同目录存在 data.z01，
// 返回 data.z01 的完整路径；否则返回空串。
//
// 用途：WinRAR 风格分卷（data.zip + data.z01…）在 7-Zip 里若直接打开 .zip 失败，
// 可改用 .z01 作为入口重试——ZipIn.cpp 在打开 .z01 时会主动去找同名的 .zip。
func Z01ForZipHead(path string) string {
	m := zipHeadRe.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return ""
	}
	dir := filepath.Dir(path)
	name := readDirFiles(dir).actual(m[1] + ".z01")
	if name != "" {
		return filepath.Join(dir, name)
	}
	return ""
}

// FirstVolumeOf 返回分卷首卷路径（若不是分卷则原样返回）。
func FirstVolumeOf(path string) string {
	v := AnalyzeVolumes(path)
	if !v.IsVolume || v.First == "" {
		return path
	}
	return filepath.Join(filepath.Dir(path), v.First)
}

// IsVolumeMember 判断文件是否是某个分卷包的「非首卷成员」：
//   - 后续卷（.002/.010、.z02/.z10、.r00/.r01、.part2+）一律是；
//   - .z01 段需要同目录存在同名 .zip/.7z/.rar 才算（WinRAR 风格分卷）。
//
// 用途：批量扫描时把分卷包的其余成员从列表中隐去，只保留首卷，避免误勾选。
func IsVolumeMember(p string) bool {
	if IsVolumeTail(p) {
		return true
	}
	lower := strings.ToLower(filepath.Base(p))
	if !strings.HasSuffix(lower, ".z01") {
		return false
	}
	stem := strings.TrimSuffix(lower, ".z01")
	files := readDirFiles(filepath.Dir(p))
	if isZipHead(stem) && files.has(stem) {
		return true
	}
	return files.has(stem + ".zip")
}
