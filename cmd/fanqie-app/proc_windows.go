//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideWindow 让子进程不弹控制台窗口
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

// afterStart 在子进程起来后挂上 job object，壳被强杀时子进程跟着死
func afterStart(cmd *exec.Cmd) {
	attachKillOnClose(cmd)
}
