//go:build !windows

package hub

import "syscall"

// detachedSysProcAttr puts a spawned hub in its own process group, so Ctrl+C
// in the terminal that started `ogcode serve` does not take the hub with it.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
