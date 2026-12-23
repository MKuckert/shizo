//go:build linux || darwin

package main

import "testing"

// The values of Go's syscall/zerrors_linux_*.go, where it has one.
func TestLinuxTCFLSH(t *testing.T) {
	for goarch, want := range map[string]uintptr{
		"amd64": 0x540b, "arm64": 0x540b, "riscv64": 0x540b, "s390x": 0x540b,
		"mips": 0x5407, "mips64le": 0x5407, "ppc64": 0x2000741f, "ppc64le": 0x2000741f,
	} {
		if got := linuxTCFLSH(goarch); got != want {
			t.Errorf("%s: %#x, want %#x", goarch, got, want)
		}
	}
}
