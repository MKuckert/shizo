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

func choose(in io.Reader, out io.Writer, m menu) (index int, ok bool, failed error) {
	draw := frameDrawer(in, out)
	if f, isFile := in.(*os.File); isFile {
		restore, err := rawMode(f)
		if err != nil {
			return 0, false, err
		}
		defer func() { failed = errors.Join(failed, restore()) }()
		if err := flushInput(f); err != nil {
			return 0, false, err
		}
	}
	if err := draw(&m); err != nil {
		return 0, false, err
	}
	buf := make([]byte, 256)
	for {
		n, err := in.Read(buf)
		for _, k := range decodeKeys(buf[:n]) {
			if done, ok := m.press(k); done {
				return m.cursor, ok, draw(&m)
			}
		}
		if err == io.EOF {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		if err := draw(&m); err != nil {
			return 0, false, err
		}
	}
}

// frameDrawer returns a function that replaces the frame it drew before.
func frameDrawer(in io.Reader, out io.Writer) func(*menu) error {
	drawn := 0
	return func(m *menu) error {
		var b strings.Builder
		if drawn > 0 {
			fmt.Fprintf(&b, "\x1b[%dA\x1b[J", drawn)
		}
		lines := m.frame(terminalSize(in))
		for _, l := range lines {
			b.WriteString(l + "\r\n")
		}
		drawn = len(lines)
		_, err := io.WriteString(out, b.String())
		return err
	}
}

func terminalSize(in io.Reader) (width, height int) {
	if f, ok := in.(*os.File); ok {
		if w, h, err := term.GetSize(int(f.Fd())); err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
}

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
