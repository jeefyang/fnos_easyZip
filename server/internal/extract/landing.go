package extract

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"easyzip/internal/apperr"
)

type tempInfo struct {
	Effective  []os.DirEntry
	SingleRoot bool
	RootName   string
}

// inspectTemp 去掉顶层垃圾项，并判定单根。有效条目为 0 表示空包。
func inspectTemp(temp string) (tempInfo, []Warning, error) {
	entries, err := os.ReadDir(temp)
	if err != nil {
		return tempInfo{}, nil, apperr.Wrap(err, "读取临时目录失败")
	}
	var info tempInfo
	var warnings []Warning
	for _, entry := range entries {
		if !isJunk(entry.Name()) {
			info.Effective = append(info.Effective, entry)
			continue
		}
		if err := os.RemoveAll(filepath.Join(temp, entry.Name())); err != nil {
			slog.Warn("清理垃圾项失败", "path", entry.Name(), "err", err)
			warnings = append(warnings, Warning{
				Code:    WarningJunkRemoveFailed,
				Message: "垃圾项清理失败：" + entry.Name(),
				Path:    filepath.Join(temp, entry.Name()),
			})
		}
	}
	if len(info.Effective) == 1 && info.Effective[0].IsDir() {
		info.SingleRoot = true
		info.RootName = info.Effective[0].Name()
	}
	return info, warnings, nil
}

// isJunk 是 SPEC §6.8 的固定五项。大小写不敏感，避免 macOS 与 Windows
// 在不同文件系统上产生的大小写差异。
func isJunk(name string) bool {
	if strings.HasPrefix(name, "._") {
		return true
	}
	switch {
	case strings.EqualFold(name, ".DS_Store"),
		strings.EqualFold(name, "Thumbs.db"),
		strings.EqualFold(name, "desktop.ini"),
		strings.EqualFold(name, "__MACOSX"):
		return true
	}
	return false
}

// land 把临时目录里的结果 rename 到 <base> 下的最终路径。
// 单根且智能开：rename temp/X 到 base/X；其余情况整目录 rename 到 base/<包名>。
// onTarget 在每次 rename 尝试前收到确切落点，供任务层在 rename 前落盘，
// 这样 phase=landing 且临时目录已消失时仍能判断最终路径是否已存在。
func land(base, temp, packageName string, info tempInfo, smart bool, onTarget func(string, uint64, uint64, bool)) (string, []Warning, error) {
	src := temp
	name := packageName
	if smart && info.SingleRoot {
		src = filepath.Join(temp, info.RootName)
		name = info.RootName
	}
	target, err := renameUnique(src, base, safeName(name), onTarget)
	if err != nil {
		return "", nil, err
	}
	var warnings []Warning
	if src != temp {
		if err := os.RemoveAll(temp); err != nil {
			slog.Warn("落位后清理临时目录失败", "temp", temp, "err", err)
			warnings = append(warnings, Warning{
				Code:    WarningTempCleanupFailed,
				Message: "已落位，但临时目录清理失败",
				Path:    temp,
			})
		}
	}
	return target, warnings, nil
}

// renameUnique 在目标已存在时按 X (2)、X (3) 递增，不覆盖、不合并。
func renameUnique(src, base, name string, onTarget func(string, uint64, uint64, bool)) (string, error) {
	for i := 0; i < 10000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)", name, i+1)
		}
		target := filepath.Join(base, candidate)
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", apperr.Wrap(err, "检查落点失败")
		}
		if onTarget != nil {
			fi, err := os.Lstat(src)
			if err != nil {
				return "", apperr.Wrap(err, "读取落位源失败")
			}
			dev, ino, hasID := fileIdentity(src, fi)
			onTarget(target, dev, ino, hasID)
		}
		if err := os.Rename(src, target); err != nil {
			// 目标可能在检查后被别处创建；若目标已出现则换下一个序号。
			if _, statErr := os.Lstat(target); statErr == nil {
				continue
			}
			return "", destNotWritable("无法落位到目标目录", err.Error())
		}
		return target, nil
	}
	return "", destNotWritable("目标目录中存在过多同名文件", name)
}

func countFiles(root string) (int64, error) {
	var n int64
	err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	return n, err
}

func safeName(name string) string {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "archive"
	}
	return name
}
