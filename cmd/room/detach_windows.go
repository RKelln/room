//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

const (
	detachedProcess        = 0x00000008
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
)

// startDetached starts the command made by mk with no console, outside the
// caller's job if the job allows it. Some harnesses run commands in a job
// object that is closed when the command ends; breaking away keeps room alive
// past it. A job that forbids breakaway refuses the start, so try once more
// without it. An exec.Cmd cannot be started twice, hence mk.
func startDetached(mk func() *exec.Cmd) (*exec.Cmd, error) {
	base := uint32(detachedProcess | createNewProcessGroup)
	cmd := mk()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: base | createBreakawayFromJob}
	if err := cmd.Start(); err == nil {
		return cmd, nil
	}
	cmd = mk()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: base}
	return cmd, cmd.Start()
}

// terminate stops room. Windows has no SIGTERM for a process without a
// console; state is saved every scan and an unsaved change is found again by the next
// scan, so a hard stop loses nothing.
func terminate(p *os.Process) error { return p.Kill() }
