package engine

import (
	"fmt"

	"easyzip/internal/apperr"
)

func apperrEngineMissing() *apperr.Error {
	return apperr.New(apperr.CodeEngineMissing, "解压引擎不可用", "重装应用或反馈诊断信息")
}

func apperrFailed(msg string, err error) *apperr.Error {
	ae := apperr.New(apperr.CodeEngineFailed, msg, "查看应用日志或反馈诊断信息")
	if err != nil {
		ae.Detail = err.Error()
	}
	return ae
}

func apperrCancelled() *apperr.Error {
	return apperr.New(apperr.CodeJobCancelled, "任务已取消", "重新入队即可")
}

func apperrPasswordRequired() *apperr.Error {
	return apperr.New(apperr.CodePasswordRequired, "需要密码", "输入密码，或从密码库选择一个")
}

func apperrPasswordWrong(tried int) *apperr.Error {
	msg := "密码不正确"
	if tried > 0 {
		msg = fmt.Sprintf("密码不正确，已试 %d 个", tried)
	}
	return apperr.New(apperr.CodePasswordWrong, msg, "换一个密码，或继续遍历密码库")
}

func apperrCorrupt() *apperr.Error {
	return apperr.New(apperr.CodeArchiveCorrupt, "压缩包损坏或格式不支持", "确认文件完整；分卷包请补齐所有分卷")
}

func apperrMissingVolume() *apperr.Error {
	return apperr.New(apperr.CodeMissingVolume, "缺少分卷或包已损坏", "补齐全部分卷后重试")
}

func apperrUnsupported() *apperr.Error {
	return apperr.New(apperr.CodeUnsupportedFormat, "不支持这种格式", "确认文件扩展名，或换用支持的压缩格式")
}

func apperrDestNotWritable() *apperr.Error {
	return apperr.New(apperr.CodeDestNotWritable, "目标目录不可写", "换一个可写目录，或检查磁盘状态")
}

func apperrDiskFull() *apperr.Error {
	return apperr.New(apperr.CodeDiskFull, "磁盘空间不足", "清理空间后重试")
}
