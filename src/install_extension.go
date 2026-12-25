package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	wrapperPlaceholder = `"__SHIZO_WRAPPER__"`
	sourcePlaceholder  = `"__SHIZO_SOURCE__"`
)

const extensionMarkerFmt = "// shizo install: sha256=%x\n"

func sourceHash(src []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(src))
}

func renderExtension(src []byte, wrapperPath string) ([]byte, error) {
	for _, ph := range []string{wrapperPlaceholder, sourcePlaceholder} {
		if n := bytes.Count(src, []byte(ph)); n != 1 {
			return nil, fmt.Errorf("embedded extension has %d %s placeholders, want 1", n, ph)
		}
	}
	quoted, err := json.Marshal(wrapperPath)
	if err != nil {
		return nil, err
	}
	b := bytes.Replace(src, []byte(sourcePlaceholder), []byte(`"`+sourceHash(src)+`"`), 1)
	b = bytes.Replace(b, []byte(wrapperPlaceholder), quoted, 1)
	return withMarker(b, extensionMarkerFmt), nil
}

func isExtensionRender(b []byte) bool { return hasMarker(b, extensionMarkerFmt) }

func extensionInstaller(kind string, src []byte) func(string) (string, error) {
	return func(path string) (string, error) {
		wrapperPath, err := ensureWrapper()
		if err != nil {
			return "", err
		}
		rendered, err := renderExtension(src, wrapperPath)
		if err != nil {
			return "", err
		}
		switch cur, err := os.ReadFile(path); {
		case os.IsNotExist(err):
		case err != nil:
			return "", fmt.Errorf("%s already exists — fix or move it first", path)
		case bytes.Equal(cur, rendered):
			if !isSymlink(path) {
				return alreadyInstalled, nil
			}
		case !isExtensionRender(cur):
			return "", fmt.Errorf("%s already exists with different content — fix or move it first", path)
		}
		return "installed " + kind, atomicWrite(path, rendered, 0o644)
	}
}

func isSymlink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// opencodeConfigRoot mirrors OpenCode's global config root: $XDG_CONFIG_HOME
// when set, else $HOME/.config (packages/util/src/global-roots.ts). A plugin
// installed anywhere else is not discovered, so the gate would silently not run.
func opencodeConfigRoot() string {
	return cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(os.Getenv("HOME"), ".config"))
}

// rename does not follow symlinks: a link at target is replaced.
func atomicWrite(target string, b []byte, mode os.FileMode) error {
	return atomicReplace(target, b, mode, func() error { return nil })
}

func atomicReplace(target string, b []byte, mode os.FileMode, check func() error) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".shizo-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

func withMarker(src []byte, format string) []byte {
	body := append([]byte{}, src...)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(body, '\n')
	}
	return fmt.Appendf(body, format, sha256.Sum256(body))
}

func hasMarker(b []byte, format string) bool {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return false
	}
	body := b[:bytes.LastIndexByte(b[:len(b)-1], '\n')+1]
	return bytes.Equal(b[len(body):], fmt.Appendf(nil, format, sha256.Sum256(body)))
}
