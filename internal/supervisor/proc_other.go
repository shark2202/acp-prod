//go:build !unix

package supervisor

import (
	"os"
	"os/exec"
)

func configureProcessGroup(*exec.Cmd) {}

func processGroupOf(cmd *exec.Cmd) int {
	if cmd.Process == nil {
		return 0
	}
	return cmd.Process.Pid
}

func killProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// ProcessGroupAlive is conservative on platforms without group signalling.
func ProcessGroupAlive(int) bool { return false }
