package engine

import (
	"strings"

	"easyzip/internal/apperr"
)

// classifyEngine 把三类外部引擎的失败输出归因成 SPEC §13 的错误码。
// 归因顺序：取消 → 超时 → 磁盘满 → 密码 → 缺卷 → 权限 → 不支持 → 损坏。
// 任何无法识别的失败一律 CORRUPT，不猜测。
func classifyEngine(res runResult, password, archive string) error {
	if res.cancelled {
		return apperrCancelled()
	}
	if res.timedOut {
		return withDetail(apperrFailed("引擎执行超时", nil), tailDetail(res.output()))
	}
	out := strings.ToLower(res.output())

	if strings.Contains(out, "no space left on device") || strings.Contains(out, "disk full") {
		return withDetail(apperrDiskFull(), tailDetail(out))
	}
	if looksPasswordIssue(out) {
		if password == "" {
			return apperrPasswordRequired()
		}
		return withDetail(apperrPasswordWrong(0), tailDetail(out))
	}

	if looksMissingVolume(out) || (isVolumeName(archive) && looksTruncated(out)) {
		return withDetail(apperrMissingVolume(), tailDetail(out))
	}

	switch {
	case strings.Contains(out, "permission denied"),
		strings.Contains(out, "access is denied"),
		strings.Contains(out, "operation not permitted"):
		return withDetail(apperr.New(apperr.CodeACLDenied, "没有权限读写目标位置", "检查目录权限后重试"), tailDetail(out))
	case strings.Contains(out, "read-only file system"),
		strings.Contains(out, "cannot create file"),
		strings.Contains(out, "cannot open output file"):
		return withDetail(apperrDestNotWritable(), tailDetail(out))
	}

	if looksUnsupported(out) {
		return withDetail(apperrUnsupported(), tailDetail(out))
	}

	// 带密码时的 data error / CRC 失败通常是密码不对；无密码时按损坏处理。
	if password != "" && looksDataError(out) {
		return withDetail(apperrPasswordWrong(0), tailDetail(out))
	}
	if looksCorrupt(out) {
		return withDetail(apperrCorrupt(), tailDetail(out))
	}
	return withDetail(apperrFailed("解压引擎执行失败", nil), tailDetail(out))
}

func looksUnsupported(s string) bool {
	for _, key := range []string{
		"unsupported method",
		"unsupported format",
		"unsupported archive",
		"is not supported",
		"not implemented",
		"unsupported feature",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func looksPasswordIssue(s string) bool {
	for _, key := range []string{
		"enter password",
		"password is required",
		"password required",
		"wrong password",
		"incorrect password",
		"password is incorrect",
		"cannot open encrypted archive",
		"can not open encrypted archive",
		"archive is encrypted",
		"encrypted archive",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func looksMissingVolume(s string) bool {
	for _, key := range []string{
		"cannot find volume",
		"can not find volume",
		"missing volume",
		"volume is missing",
		"cannot open volume",
		"next volume",
		"volume not found",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func looksTruncated(s string) bool {
	for _, key := range []string{
		"unexpected end of archive",
		"unexpected end of data",
		"truncated",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func looksDataError(s string) bool {
	for _, key := range []string{
		"data error",
		"crc failed",
		"crc error",
		"checksum error",
		"headers error",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func looksCorrupt(s string) bool {
	for _, key := range []string{
		"data error",
		"crc failed",
		"crc error",
		"checksum error",
		"headers error",
		"unexpected end of archive",
		"unexpected end of data",
		"can not open the file as archive",
		"cannot open the file as archive",
		"is not archive",
		"truncated",
		"corrupt",
	} {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func withDetail(ae *apperr.Error, detail string) *apperr.Error {
	if ae != nil {
		ae.Detail = detail
	}
	return ae
}

func tailDetail(s string) string {
	const max = 4000
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}
