//go:build windows

package tunnel

import (
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
)

// detachedSysProcAttr keeps a spawned cloudflared out of the console's
// process group, so closing the terminal that started it does not close the
// tunnel. Mirrors hub's sys_windows.go.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x00000200} // CREATE_NEW_PROCESS_GROUP
}

// killPID terminates pid and its child tree with taskkill /T /F, since
// windows has no process-group kill.
func killPID(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("tunnel: invalid pid %d", pid)
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(out))
	}
	return nil
}
