//go:build linux || darwin

package main

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// tcflush(f, TCIFLUSH). syscall lacks the request on some Linux architectures,
// amd64 included, so the numbers are spelled out.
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

func linuxTCFLSH(goarch string) uintptr {
	switch goarch {
	case "mips", "mipsle", "mips64", "mips64le":
		return 0x5407
	case "ppc64", "ppc64le":
		return 0x2000741f
	}
	return 0x540b
}
