//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// lockFile takes a lock on f without waiting, exclusive or shared. The system drops it
// when the process ends, however it ends.
func lockFile(f *os.File, exclusive bool) error {
	const exclusiveLock, failImmediately = 0x2, 0x1
	flags := uintptr(failImmediately)
	if exclusive {
		flags |= exclusiveLock
	}
	var ol syscall.Overlapped
	r, _, e := lockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		return e
	}
	return nil
}
