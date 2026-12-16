//go:build !windows

package audiodrm

import (
	"os/exec"

	"fanqie-go/internal/fcutil"
)

func hideCmd(cmd *exec.Cmd) {
	fcutil.PrepareMediaCommand(cmd)
}
