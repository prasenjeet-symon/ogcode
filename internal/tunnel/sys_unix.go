//go:build !windows

package tunnel

import (
	"fmt"
	"syscall"
)

// detachedSysProcAttr puts a spawned cloudflared in its own process group,
// so Ctrl+C in the terminal that ran `ogcode tunnel start` does not take the
// tunnel with it. Mirrors hub's sys_unix.go.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killPID terminates pid's whole process group (cloudflared was spawned with
// Setpgid, so the group id is the pid) with SIGTERM.
func killPID(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("tunnel: invalid pid %d", pid)
	}
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		return err
	}
	return nil
}
