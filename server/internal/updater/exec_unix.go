//go:build !windows

package updater

import (
	"os/exec"
	"syscall"
)

// configureWatchdog 让看门狗脱离当前进程组：exec 后本进程被替换，
// 看门狗仍需在后台继续 30 秒健康检查。
func configureWatchdog(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Exec 用新二进制原地替换当前进程，PID 保持不变（SPEC §8.4、ADR 0005）。
func Exec(path string, args, env []string) error {
	return syscall.Exec(path, args, env)
}
