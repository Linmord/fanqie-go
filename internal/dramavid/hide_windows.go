//go:build windows

package dramavid

import (
	"os/exec"
	"syscall"

	"fanqie-go/internal/fcutil"
)

// hideCmd 让 ffmpeg/ffprobe 子进程不弹控制台窗口。
func hideCmd(cmd *exec.Cmd) {
	fcutil.PrepareMediaCommand(cmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
