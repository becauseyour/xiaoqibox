//go:build linux || darwin || freebsd || netbsd || openbsd

package spider

import (
	"errors"
	"os"
	"syscall"
)

// procGroupAttr 让脚本进程单独成一个进程组。
// 返回 nil 在不支持 Setpgid 的平台上等于不分组，行为与原先一致。
func procGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 收掉整组进程（父进程 + 它 fork 出来的子进程）。
func killProcessGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		// 进程已经自己退了，不算错误
		return nil
	}
	// 拿不到进程组时退回只杀父进程，至少不让调用方一直等
	if err != nil {
		if p, perr := os.FindProcess(pid); perr == nil {
			_ = p.Kill()
		}
	}
	return err
}
