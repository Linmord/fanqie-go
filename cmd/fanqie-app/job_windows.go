//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

// 把子进程放进一个 job object，并设置「job 关闭时杀掉所有成员」。
// 这样即使壳被强杀（任务管理器 / Stop-Process -Force），服务端也不会变成孤儿。
var (
	modkernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW        = modkernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject = modkernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObj   = modkernel32.NewProc("AssignProcessToJobObject")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
)

func attachKillOnClose(cmd *exec.Cmd) {
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION 在 x64 上 144 字节，LimitFlags 位于偏移 16
	buf := make([]byte, 144)
	*(*uint32)(unsafe.Pointer(&buf[16])) = jobObjectLimitKillOnJobClose
	procSetInformationJobObject.Call(job, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))

	const (
		processSetQuota  = 0x0100
		processTerminate = 0x0001
	)
	h, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	procAssignProcessToJobObj.Call(job, uintptr(h))
}
