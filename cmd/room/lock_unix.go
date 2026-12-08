//go:build !windows

package main

import (
	"os"
	"syscall"
)

// lockFile takes a lock on f without waiting, exclusive or shared. The system drops it
// when the process ends, however it ends.
func lockFile(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	return syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
}
