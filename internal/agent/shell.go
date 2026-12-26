package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// Shell runs a check's command in dir and returns its output. Checks run
// code an agent wrote, so the command sees a scrubbed environment plus the
// names in extraEnv. Whatever it started is stopped when it ends or ctx
// does, so a server left in the background cannot hold up the line.
func Shell(ctx context.Context, dir, command string, extraEnv []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = ShellEnvironment(os.Environ(), extraEnv)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	stopGroup(cmd)
	if errors.Is(err, exec.ErrWaitDelay) { // it passed, but a child kept its output open
		err = nil
	}
	return out, err
}
