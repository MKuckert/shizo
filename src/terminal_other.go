//go:build !linux && !darwin

package main

import (
	"errors"
	"os"
)

func flushInput(f *os.File) error { return errors.New("not supported on this platform") }
