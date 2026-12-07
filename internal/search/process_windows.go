//go:build windows

package search

import (
	"os/exec"
)

// setBridgeProcessGroup is a no-op on Windows. Stop() still terminates the
// direct Node child; orphaned Chromium processes are less of a concern here
// because the bridge is always launched as a direct subprocess.
func setBridgeProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup kills the direct bridge process on Windows.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}