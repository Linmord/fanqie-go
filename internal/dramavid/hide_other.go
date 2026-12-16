//go:build !windows

package dramavid

import (
	"os/exec"

	"fanqie-go/internal/fcutil"
)

func hideCmd(cmd *exec.Cmd) {
	fcutil.PrepareMediaCommand(cmd)
}
