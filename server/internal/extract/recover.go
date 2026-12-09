package extract

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"easyzip/internal/apperr"
)

// 恢复流程专用的哨兵错误。任务层据此区分「没有可恢复的临时目录」
// 与真正的落位失败。
var (
	ErrNoTemp    = errors.New("extract: 临时目录不存在")
	ErrEmptyTemp = errors.New("extract: 临时目录为空")
)

// TempDir 返回 <base> 下属于 jobID 的临时目录。base 必须是绝对路径，
// jobID 只允许安全字符，避免任务元数据被篡改后拼出越界路径。
func TempDir(base, jobID string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" || !filepath.IsAbs(base) {
		return "", apperr.New(apperr.CodeInvalidRequest, "目标目录不合法", "重新提交任务")
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return "", invalidJobID()
	}
	id, err := normalizeJobID(jobID)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Clean(base), tempDirName(id)), nil
}

// RemoveTemp 只删除任务元数据登记的、属于该 job 的临时目录。
// 绝不扫描或删除未知的 .easyzip-tmp-*；base 必须是已通过 paths.Guard
// 与 authz 的真实路径。
func RemoveTemp(base, jobID string) error {
	temp, err := TempDir(base, jobID)
	if err != nil {
		return err
	}
	return os.RemoveAll(temp)
}

// HasContent 报告路径是否已存在且非空。符号链接一律视为不存在，
// 避免把别处创建的链接误判成本次落位结果。
func HasContent(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if fi.Mode().IsRegular() {
		return fi.Size() > 0
	}
	if !fi.IsDir() {
		return false
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) > 0
}

// MatchesIdentity 报告 path 的 dev+ino 是否与落位前记录的源身份一致。
// rename 不改变 inode，因此它能区分「本次 rename 真的完成了」与
// 「目标路径恰好被别处创建」。hasID 为 false 的平台退化为只看路径存在。
func MatchesIdentity(path string, dev, ino uint64) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	gotDev, gotIno, ok := fileIdentity(path, fi)
	return ok && gotDev == dev && gotIno == ino
}

// TempSize 返回任务临时目录内普通文件的字节总数，用于停滞看门狗判断
// 「没有进度回调但仍在写入」的引擎。路径不合法或目录不存在时返回 0。
func TempSize(base, jobID string) int64 {
	temp, err := TempDir(base, jobID)
	if err != nil {
		return 0
	}
	var n int64
	_ = filepath.WalkDir(temp, func(_ string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if fi, infoErr := d.Info(); infoErr == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}

// RecoverLanding 不重新解压，直接用已存在的临时目录重做 R6 落位。
// onTarget 与正常解压一致，在 rename 前收到确切目标路径与源 dev/ino。
// base 必须是已通过 paths.Guard 与 authz 的真实路径。
func RecoverLanding(base, jobID, packageName string, smart bool, onTarget func(string, uint64, uint64, bool)) (string, []Warning, error) {
	temp, err := TempDir(base, jobID)
	if err != nil {
		return "", nil, err
	}
	fi, err := os.Lstat(temp)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, ErrNoTemp
	}
	if err != nil {
		return "", nil, apperr.Wrap(err, "读取临时目录失败")
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", nil, destNotWritable("临时目录被占用，无法恢复落位", temp)
	}
	info, junkWarnings, err := inspectTemp(temp)
	if err != nil {
		return "", nil, err
	}
	if len(info.Effective) == 0 {
		return "", junkWarnings, ErrEmptyTemp
	}
	if packageName == "" {
		packageName = "archive"
	}
	target, landWarnings, err := land(base, temp, packageName, info, smart, onTarget)
	warnings := append(junkWarnings, landWarnings...)
	if err != nil {
		return "", warnings, err
	}
	return target, warnings, nil
}
