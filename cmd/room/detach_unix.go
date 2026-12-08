//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// startDetached starts the command made by mk in its own session, so closing
// the terminal, or a harness ending the command's process group, does not stop it.
func startDetached(mk func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := mk()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}

func terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }
