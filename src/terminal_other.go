//go:build !linux && !darwin

package main

import (
	"errors"
	"os"
)

// flushInput fails, so nothing can be confirmed (shizo is Unix-only in practice).
func flushInput(f *os.File) error { return errors.New("not supported on this platform") }
