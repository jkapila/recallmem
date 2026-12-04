//go:build !windows

package main

import "syscall"

// detachAttr starts the child in its own session, so it survives the hook's exit.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
