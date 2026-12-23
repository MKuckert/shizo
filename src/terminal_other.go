//go:build !linux && !darwin

package main

import (
	"errors"
	"os"
)

// ioctlIsTerminal is a no-op on platforms without the TIOCGWINSZ syscall
// (shizo is Unix-only in practice); docs output stays raw there.
func ioctlIsTerminal(f *os.File) bool { return false }

// flushInput fails where ioctlIsTerminal does, so nothing can be confirmed.
func flushInput(f *os.File) error { return errors.New("not supported on this platform") }
