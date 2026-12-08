//go:build windows

package engine

import (
	"os/exec"
	"syscall"
)

// configureProcess 在 Windows 上建独立进程组，便于取消时整组终止。
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// terminateProcess 在 Windows 上只能终止直接子进程；开发环境够用，
// 生产运行在 Linux，走 process_unix.go 的进程组语义。
func terminateProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func forceKillProcess(cmd *exec.Cmd) {
	terminateProcess(cmd)
}
