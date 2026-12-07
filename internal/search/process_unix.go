//go:build !windows

package search

import (
	"log/slog"
	"os/exec"
	"syscall"
)

// setBridgeProcessGroup places the Node.js bridge (and its Chromium children)
// in their own process group. This mirrors the bash tool's approach: when the
// parent ogcode dies abruptly (SIGKILL, crash) or calls Stop(), we can kill the
// entire group instead of just the direct Node child — so Chromium doesn't
// survive as an orphan holding port 7331.
func setBridgeProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup SIGKILLs the whole process group led by the bridge, if any.
// It is safe to call multiple times and when the process is already gone.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Negative PID targets the process group led by the bridge.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		slog.Warn("search bridge: kill process group", "err", err)
	}
	// Belt-and-suspenders: also signal the direct child directly.
	_ = cmd.Process.Signal(syscall.SIGKILL)
}