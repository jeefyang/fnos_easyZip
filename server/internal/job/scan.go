package job

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/paths"
)

// ScanPackage 是文件夹首层扫描得到的一个逻辑压缩包。
type ScanPackage struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	Size         int64    `json:"size"`
	IsVolume     bool     `json:"isVolume"`
	Total        int      `json:"total"`
	Missing      []string `json:"missing,omitempty"`
	MissingFirst bool     `json:"missingFirst,omitempty"`
}

// ScanResult 是 GET /api/fs/scan 的结果。
type ScanResult struct {
	Path     string        `json:"path"`
	Packages []ScanPackage `json:"packages"`
}

// Scan 只扫描目录第一层，把分卷成员收成一个逻辑包；不递归子目录。
func (m *Manager) Scan(ctx context.Context, uid int, dir string) (ScanResult, error) {
	out := ScanResult{Packages: []ScanPackage{}}
	if uid <= 0 {
		return out, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if m.access == nil {
		return out, apperr.New(apperr.CodeInternal, "授权服务未配置", "反馈诊断信息")
	}
	real, err := m.access.Check(ctx, uid, authz.OpRead, dir)
	if err != nil {
		return out, err
	}
	if len(real) != 1 {
		return out, apperr.New(apperr.CodeInternal, "目录解析异常", "反馈诊断信息")
	}
	root := real[0]
	out.Path = root
	st, err := os.Stat(root)
	if err != nil {
		return out, apperr.NotFound()
	}
	if !st.IsDir() {
		return out, apperr.New(apperr.CodePathNotFound, "该路径不是目录", "请选择目录")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out, apperr.Wrap(err, "读取目录失败")
	}

	seen := make(map[string]bool)
	var members []string
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		if !paths.IsArchiveName(name) {
			continue
		}
		full := filepath.Join(root, name)
		info := paths.ResolveVolumeGroup(full)
		if info.IsVolume {
			key := info.First
			if key == "" {
				key = paths.PackageStem(name)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			first := filepath.Join(root, info.First)
			var statErr error = os.ErrNotExist
			if info.First != "" {
				_, statErr = os.Stat(first)
			}
			pkg := ScanPackage{
				Name:         paths.PackageStem(name),
				Path:         full,
				IsVolume:     true,
				Total:        info.Total,
				MissingFirst: statErr != nil,
			}
			for _, missing := range info.Missing {
				pkg.Missing = append(pkg.Missing, volumeNumber(missing))
			}
			if statErr == nil {
				pkg.Path = first
			}
			for _, member := range info.Members {
				memberPath := filepath.Join(root, member)
				members = append(members, memberPath)
				if fi, err := os.Stat(memberPath); err == nil {
					pkg.Size += fi.Size()
				}
			}
			out.Packages = append(out.Packages, pkg)
			continue
		}
		if seen[full] {
			continue
		}
		seen[full] = true
		pkg := ScanPackage{Name: paths.PackageStem(name), Path: full, Total: 1}
		if fi, err := e.Info(); err == nil {
			pkg.Size = fi.Size()
		}
		members = append(members, full)
		out.Packages = append(out.Packages, pkg)
	}

	// 扫描同样走判定链：一次 ACL 覆盖本层全部候选路径。
	if len(members) > 0 {
		if _, err := m.access.Check(ctx, uid, authz.OpRead, members...); err != nil {
			return out, err
		}
	}
	sort.SliceStable(out.Packages, func(i, j int) bool {
		return naturalLess(out.Packages[i].Name, out.Packages[j].Name)
	})
	return out, nil
}

// naturalLess 按路径自然序比较：a2 排在 a10 前。
func naturalLess(a, b string) bool {
	a = strings.ToLower(a)
	b = strings.ToLower(b)
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if isASCIIDigit(a[i]) && isASCIIDigit(b[j]) {
			si, sj := i, j
			for i < len(a) && isASCIIDigit(a[i]) {
				i++
			}
			for j < len(b) && isASCIIDigit(b[j]) {
				j++
			}
			na := strings.TrimLeft(a[si:i], "0")
			nb := strings.TrimLeft(b[sj:j], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		if a[i] != b[j] {
			return a[i] < b[j]
		}
		i++
		j++
	}
	return len(a)-i < len(b)-j
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }
