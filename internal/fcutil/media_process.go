package fcutil

import (
	"os"
	"os/exec"
	"strings"
)

func PrepareMediaCommand(cmd *exec.Cmd) {
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	filtered := env[:0]
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			filtered = append(filtered, entry)
			continue
		}
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		}
		filtered = append(filtered, entry)
	}
	cmd.Env = filtered
}
