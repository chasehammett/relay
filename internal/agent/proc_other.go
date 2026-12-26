//go:build !unix

package agent

import "os/exec"

// ownProcessGroup is a no-op where process groups are not available; the
// default cancellation (kill the process) and WaitDelay still apply.
func ownProcessGroup(*exec.Cmd) {}

func stopGroup(*exec.Cmd) {}
