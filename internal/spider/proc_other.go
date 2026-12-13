//go:build !(linux || darwin || freebsd || netbsd || openbsd)

package spider

import "syscall"

// procGroupAttr 当前平台不支持进程组，交给 exec.CommandContext 默认处理。
func procGroupAttr() *syscall.SysProcAttr { return nil }

// killProcessGroup 当前平台没有进程组语义，返回 nil 让默认的 Kill 生效。
func killProcessGroup(pid int) error { return nil }
