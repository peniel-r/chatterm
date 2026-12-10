//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// detach gives the backend its own process group: Ctrl+C in this terminal
// must not stop it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
