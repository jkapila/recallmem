//go:build windows

package state

import (
	"syscall"
)

// detachAttr starts the child in a new process group, detached from the console.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x00000200 | 0x00000008} // CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS
}
