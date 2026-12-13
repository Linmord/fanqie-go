//go:build !windows

package audiodrm

import "os/exec"

func hideCmd(cmd *exec.Cmd) {}
