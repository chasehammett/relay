//go:build unix

package agent

import (
	"os/exec"
	"syscall"
)

// stopGroup kills what a finished command left running.
func stopGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // no such group: nothing was left
	}
}

// ownProcessGroup starts cmd in its own process group and, on cancellation,
// kills the whole group: agents like Claude Code start child processes, and
// killing only the parent would leave them running.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
