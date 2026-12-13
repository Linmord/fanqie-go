//go:build !windows

package dramavid

import "os/exec"

func hideCmd(cmd *exec.Cmd) {}
