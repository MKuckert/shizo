package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// The I/O half of the menu (menu.go). Raw mode lasts for one menu only, so the
// confirmation that follows reads a normal line.

// choose shows a menu and returns the index of the selected item. ok is false
// if the operator cancelled, which the end of the input counts as.
func choose(in io.Reader, out io.Writer, m menu) (index int, ok bool, failed error) {
	size := func() (width, height int) { return 80, 24 }
	if f, isFile := in.(*os.File); isFile {
		restore, err := rawMode(f)
		if err != nil {
			return 0, false, err
		}
		defer func() { failed = errors.Join(failed, restore()) }()
		// Keys typed or pasted before the menu was there are no answer to it.
		if err := flushInput(f); err != nil {
			return 0, false, err
		}
		size = func() (int, int) {
			if w, h, err := term.GetSize(int(f.Fd())); err == nil && w > 0 && h > 0 {
				return w, h
			}
			return 80, 24
		}
	}

	drawn := 0
	draw := func() error {
		var b strings.Builder
		if drawn > 0 {
			fmt.Fprintf(&b, "\x1b[%dA\x1b[J", drawn)
		}
		lines := m.frame(size())
		for _, l := range lines {
			b.WriteString(l + "\r\n")
		}
		drawn = len(lines)
		_, err := io.WriteString(out, b.String())
		return err
	}
	if err := draw(); err != nil {
		return 0, false, err
	}
	buf := make([]byte, 256)
	for {
		n, err := in.Read(buf)
		for _, k := range decodeKeys(buf[:n]) {
			if done, ok := m.press(k); done {
				return m.cursor, ok, draw()
			}
		}
		if err == io.EOF {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		if err := draw(); err != nil {
			return 0, false, err
		}
	}
}

// rawMode switches the terminal to raw mode. restore undoes it; a signal that
// would end the process does so first.
func rawMode(f *os.File) (restore func() error, err error) {
	fd := int(f.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	signals, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-signals:
			term.Restore(fd, state)
			os.Exit(1)
		case <-done:
		}
	}()
	return func() error {
		signal.Stop(signals)
		close(done)
		return term.Restore(fd, state)
	}, nil
}
