//go:build windows

package updater

import (
	"errors"
	"os/exec"
)

func configureWatchdog(*exec.Cmd) {}

// Exec 只在 unix 上可用；Windows 开发环境安装后需手动重启。
func Exec(string, []string, []string) error {
	return errors.New("热更新 exec 仅支持 Linux")
}
