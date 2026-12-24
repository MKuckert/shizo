package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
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

func installExtension(project, global string, src []byte, kind string, useGlobal bool, stdout, stderr io.Writer) int {
	target := project
	if useGlobal {
		target = global
	}
	wrapperPath, err := ensureWrapper()
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	rendered, err := renderExtension(src, wrapperPath)
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	cur, err := os.ReadFile(target)
	if !os.IsNotExist(err) {
		if err != nil {
			fmt.Fprintf(stderr, "install: %s already exists — fix or move it first\n", target)
			return 1
		}
		upToDate, untouchedOlderRender := bytes.Equal(cur, rendered), isExtensionRender(cur)
		switch {
		case !upToDate && !untouchedOlderRender:
			fmt.Fprintf(stderr, "install: %s already exists with different content — fix or move it first\n", target)
			return 1
		case upToDate && !isSymlink(target):
			fmt.Fprintf(stdout, "already installed -> %s\n", target)
			return 0
		}
	}
	if err := atomicWrite(target, rendered, 0o644); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed %s -> %s\n", kind, target)
	return 0
}

func isSymlink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

func installPiExtension(global bool, stdout, stderr io.Writer) int {
	return installExtension(filepath.Join(".pi", "extensions", "shizo.ts"),
		filepath.Join(os.Getenv("HOME"), ".pi", "agent", "extensions", "shizo.ts"),
		embeddedPiExtension, "pi extension", global, stdout, stderr)
}

// opencodeConfigRoot mirrors OpenCode's global config root: $XDG_CONFIG_HOME
// when set, else $HOME/.config (packages/util/src/global-roots.ts). A plugin
// installed anywhere else is not discovered, so the gate would silently not run.
func opencodeConfigRoot() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg
	}
	return filepath.Join(os.Getenv("HOME"), ".config")
}

func installOpencodePlugin(global bool, stdout, stderr io.Writer) int {
	return installExtension(filepath.Join(".opencode", "plugins", "shizo.js"),
		filepath.Join(opencodeConfigRoot(), "opencode", "plugins", "shizo.js"),
		embeddedOpencodePlugin, "opencode plugin", global, stdout, stderr)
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
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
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
