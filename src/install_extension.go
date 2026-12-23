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

// `shizo install pi-extension|opencode-plugin`: renders the embedded agent
// extensions with the wrapper path written in (docs/PI.md, docs/OPENCODE.md),
// plus the never-clobber file helpers the skill install shares.

// Quoted tokens in the embedded agent extensions that renderExtension
// replaces: the materialized wrapper path, so the installed extension spawns
// the wrapper this install wrote, and the source hash it compares with
// `shizo info` to notice it is stale (docs/PI.md, docs/OPENCODE.md).
const (
	wrapperPlaceholder = `"__SHIZO_WRAPPER__"`
	sourcePlaceholder  = `"__SHIZO_SOURCE__"`
)

// extensionMarkerFmt is the trailing checksum line of a rendered extension, a
// comment in both TS and JS (see withMarker).
const extensionMarkerFmt = "// shizo install: sha256=%x\n"

// sourceHash identifies an embedded extension source. A content hash, not the
// version: `version` is "dev" for every plain build, and most releases leave
// the extensions unchanged. Pure.
func sourceHash(src []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(src))
}

// renderExtension returns src with its own hash and the materialized wrapper
// path substituted for the placeholders, followed by a checksum marker. The
// path is JSON-quoted, a valid TS and JS string literal that escapes any
// special characters. Pure.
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

// isExtensionRender reports whether b is an untouched extension render from
// any shizo version (see hasMarker). Pure.
func isExtensionRender(b []byte) bool { return hasMarker(b, extensionMarkerFmt) }

// installExtension copies the embedded agent extension into target with the
// materialized wrapper path written in (docs/PI.md, docs/OPENCODE.md). The
// extension spawns that wrapper on every shell call, so a bare release binary
// self-installs completely — including on a no-op re-run. Idempotent: an
// identical regular file is left alone; an untouched previous render
// (isExtensionRender: an older source, or the binary moved) is updated in
// place; any other existing file is refused, never overwritten. Stale symlinks from older installs are
// replaced by the regular copy so they cannot dangle. The replacement is
// written to a temp file and renamed into place, so an existing extension is
// never missing or partially written.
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
		if !bytes.Equal(cur, rendered) {
			if !isExtensionRender(cur) {
				fmt.Fprintf(stderr, "install: %s already exists with different content — fix or move it first\n", target)
				return 1
			}
			// A previous render of an older source or with a different wrapper
			// path (the binary moved since): update in place, like
			// claude-hook's stale entry.
		} else if fi, lerr := os.Lstat(target); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
			fmt.Fprintf(stdout, "already installed -> %s\n", target)
			return 0
		}
		// else: identical content behind a symlink: migrate to a regular file
		// below.
	}
	// A broken symlink also reaches here (ReadFile saw IsNotExist); the
	// rename below replaces it, since rename does not follow symlinks.
	if err := atomicWrite(target, rendered); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed %s -> %s\n", kind, target)
	return 0
}

// installPiExtension installs the pi extension into .pi/extensions/shizo.ts
// (project) or $HOME/.pi/agent/extensions/shizo.ts (--global).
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

// installOpencodePlugin installs the OpenCode plugin into
// .opencode/plugins/shizo.js (project) or <config root>/opencode/plugins/shizo.js
// (--global; $XDG_CONFIG_HOME or $HOME/.config, see opencodeConfigRoot).
func installOpencodePlugin(global bool, stdout, stderr io.Writer) int {
	return installExtension(filepath.Join(".opencode", "plugins", "shizo.js"),
		filepath.Join(opencodeConfigRoot(), "opencode", "plugins", "shizo.js"),
		embeddedOpencodePlugin, "opencode plugin", global, stdout, stderr)
}

// atomicWrite writes b to target (0644, parent dirs created) via a temp file
// renamed into place, so an existing file is never missing or partially
// written. rename does not follow symlinks: a link at target is replaced.
func atomicWrite(target string, b []byte) error {
	return atomicReplace(target, b, 0o644, func() error { return nil })
}

// atomicReplace is atomicWrite with a file mode and a last check, run right
// before the rename; an error from it leaves target alone.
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
	// CreateTemp makes the file 0600; set the wanted mode before the rename,
	// which lands in the same directory and preserves it (writeSettings pattern).
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// withMarker returns src (newline-terminated) followed by a marker line: format
// applied to the sha256 of every byte before it. Pure.
func withMarker(src []byte, format string) []byte {
	body := append([]byte{}, src...)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(body, '\n')
	}
	return fmt.Appendf(body, format, sha256.Sum256(body))
}

// hasMarker reports whether b's last line is a marker whose hash matches
// everything before it. A hand edit anywhere, a missing marker, or a foreign
// file is not. Pure.
func hasMarker(b []byte, format string) bool {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return false
	}
	body := b[:bytes.LastIndexByte(b[:len(b)-1], '\n')+1]
	return bytes.Equal(b[len(body):], fmt.Appendf(nil, format, sha256.Sum256(body)))
}
