//go:build linux

package core

import (
	"os"
	"syscall"
	"unsafe"
)

func terminalInput() bool { return terminalFile(os.Stdin) }

func terminalFile(file *os.File) bool {
	var term syscall.Termios
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&term)))
	return err == 0
}
