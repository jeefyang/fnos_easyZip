package paths

import (
	"path/filepath"
	"strings"
)

// archiveSuffixes 是可剥离的压缩后缀。按长度从长到短匹配，避免 .tar.gz
// 被先当成 .gz 处理；循环剥离直到没有可识别后缀。
var archiveSuffixes = []string{
	".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst", ".tar.lz4", ".tar.br",
	".tbz2", ".tbz", ".txz", ".tzst", ".tbr", ".tgz",
	".zipx", ".7z", ".zip", ".rar", ".tar",
	".bz2", ".zst", ".lz4", ".br", ".gz", ".xz",
	".cab", ".iso", ".arj", ".lzh", ".lha", ".cpio", ".rpm", ".deb", ".xar", ".wim",
}

// IsArchiveName 判断文件名是否是受支持的压缩包或分卷成员。
// 只按扩展名与分卷命名族判断，不读文件内容。
func IsArchiveName(name string) bool {
	lower := strings.ToLower(filepath.Base(name))
	if numericVolRe.MatchString(lower) || zVolRe.MatchString(lower) ||
		partVolRe.MatchString(lower) || rarTailRe.MatchString(lower) {
		return true
	}
	for _, suffix := range archiveSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// PackageStem 按 SPEC §6.2 的包名主干规则剥名：先剥分卷标记，再反复剥
// 压缩后缀，直到不再变化。a.7z.001、a.part01.rar、a.tar.gz 都得到 a。
func PackageStem(name string) string {
	base := filepath.Base(name)
	if base == "" || base == "." {
		return "archive"
	}

	if m := numericVolRe.FindStringSubmatch(base); m != nil {
		base = m[1]
	} else if m := zVolRe.FindStringSubmatch(base); m != nil {
		base = m[1]
	} else if m := partVolRe.FindStringSubmatch(base); m != nil {
		base = m[1]
	} else if rarTailRe.MatchString(base) {
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if !strings.HasSuffix(strings.ToLower(stem), ".rar") {
			stem += ".rar"
		}
		base = stem
	}

	for {
		lower := strings.ToLower(base)
		cut := ""
		for _, suffix := range archiveSuffixes {
			if strings.HasSuffix(lower, suffix) && len(base) > len(suffix) {
				cut = base[:len(base)-len(suffix)]
				break
			}
		}
		if cut == "" {
			break
		}
		base = cut
	}

	if base == "" || base == "." || base == ".." {
		return "archive"
	}
	return base
}
