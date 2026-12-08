//go:build windows

package hub

import "syscall"

// detachedSysProcAttr keeps a spawned hub out of the console's process group,
// so closing the terminal that started it does not close the hub.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x00000200} // CREATE_NEW_PROCESS_GROUP
}
