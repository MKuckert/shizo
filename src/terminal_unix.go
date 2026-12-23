//go:build linux || darwin

package main

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// ioctlIsTerminal asks the kernel whether f is a terminal via TIOCGWINSZ.
// A character-device stat alone is not enough: /dev/null passes it but has
// no tty, and pagers launched for it would block or misbehave.
func ioctlIsTerminal(f *os.File) bool {
	var ws struct{ Row, Col, Xpixel, Ypixel uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	return errno == 0
}

// flushInput drops what was typed on the terminal f but not read yet, including
// a line without its Enter: tcflush(f, TCIFLUSH). syscall lacks the request on
// some Linux architectures, amd64 included, so the numbers are spelled out.
func flushInput(f *os.File) error {
	var errno syscall.Errno
	if runtime.GOOS == "darwin" {
		const tiocflush, fread = 0x80047410, 1
		what := int32(fread)
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), tiocflush, uintptr(unsafe.Pointer(&what)))
	} else {
		const tciflush = 0
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), linuxTCFLSH(runtime.GOARCH), tciflush)
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// linuxTCFLSH is the TCFLSH ioctl number, which differs by architecture.
func linuxTCFLSH(goarch string) uintptr {
	switch goarch {
	case "mips", "mipsle", "mips64", "mips64le":
		return 0x5407
	case "ppc64", "ppc64le":
		return 0x2000741f
	}
	return 0x540b
}
