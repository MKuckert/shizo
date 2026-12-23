package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// `shizo install claude-hook`: writes the wrapper and registers it in a Claude
// Code settings file (docs/CLAUDE_CODE_HOOKS.md).

// installExe resolves this executable; var so tests can override.
var installExe = os.Executable

// installClaudeHook registers the wrapper in the settings file scope names:
// --global, --local, or the project's by default.
func installClaudeHook(scope string, stdout, stderr io.Writer) int {
	var target string
	switch scope {
	case "--global":
		target = filepath.Join(os.Getenv("HOME"), ".claude", "settings.json")
	case "--local":
		target = filepath.Join(".claude", "settings.local.json")
	default:
		target = filepath.Join(".claude", "settings.json")
	}

	cmd, err := ensureWrapper()
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}

	settings, err := readSettings(target)
	if err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}

	changed, err := addBashHook(settings, cmd)
	if err != nil {
		fmt.Fprintf(stderr, "install: %s %v — fix or move it first\n", target, err)
		return 1
	}
	if !changed {
		fmt.Fprintf(stdout, "already installed -> %s\n", target)
		return 0
	}

	if err := writeSettings(target, settings); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed hook -> %s\n", target)
	return 0
}

// ensureWrapper resolves the shizo.sh next to the running binary, writing it
// from the embedded source if missing. We register the wrapper, never the
// binary (docs/CLAUDE_CODE_HOOKS.md). A present file that differs from the
// embedded source is refused, never overwritten: an operator may have patched
// it.
func ensureWrapper() (string, error) {
	dir, err := exeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "shizo.sh")
	cur, err := os.ReadFile(p)
	switch {
	case os.IsNotExist(err):
		if err := os.WriteFile(p, embeddedWrapper, 0o644); err != nil {
			return "", fmt.Errorf("cannot write wrapper %s: %w", p, err)
		}
		// WriteFile's mode is umask-masked; the hook needs the exec bit.
		if err := os.Chmod(p, 0o755); err != nil {
			return "", fmt.Errorf("cannot make wrapper %s executable: %w", p, err)
		}
	case err != nil:
		return "", fmt.Errorf("cannot read wrapper %s: %w", p, err)
	default:
		if !bytes.Equal(cur, embeddedWrapper) {
			return "", fmt.Errorf("%s differs from the wrapper built into this binary — review and remove it first", p)
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o100 == 0 {
			// Our own content, exec bit lost: restore it rather than register
			// a wrapper the hook cannot spawn.
			if err := os.Chmod(p, 0o755); err != nil {
				return "", fmt.Errorf("cannot make wrapper %s executable: %w", p, err)
			}
		}
	}
	return p, nil
}

// exeDir is the directory holding the running binary, symlinks resolved —
// the engine dir for every install method (make install, brew, ...). A brew
// keg dir is swapped for its version-independent opt link — only if that link
// points back at this keg — so a registered hook survives `brew upgrade` +
// `brew cleanup`.
func exeDir() (string, error) {
	exe, err := installExe()
	if err != nil {
		return "", fmt.Errorf("cannot locate the shizo binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	// Only an opt link that resolves to this very keg is used: a stale or
	// foreign opt dir would register a wrapper that is not ours.
	if opt := brewOptDir(dir); opt != "" {
		if r, err := filepath.EvalSymlinks(opt); err == nil && r == dir {
			return opt, nil
		}
	}
	return dir, nil
}

// brewOptDir maps <prefix>/Cellar/<formula>/<version>/bin to
// <prefix>/opt/<formula>/bin, or returns "" for any other dir. Pure.
func brewOptDir(dir string) string {
	if filepath.Base(dir) != "bin" {
		return ""
	}
	keg := filepath.Dir(dir)        // .../Cellar/<formula>/<version>
	formula := filepath.Dir(keg)    // .../Cellar/<formula>
	cellar := filepath.Dir(formula) // .../Cellar
	if filepath.Base(cellar) != "Cellar" {
		return ""
	}
	return filepath.Join(filepath.Dir(cellar), "opt", filepath.Base(formula), "bin")
}

func readSettings(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (%v) — fix or move it first", path, err)
	}
	return m, nil
}

// addBashHook merges the command into hooks.PreToolUse's "Bash" matcher,
// creating any missing level. Returns false if the wrapper is already
// registered there (idempotent re-run). A key that exists with an unexpected
// shape is an error, never an overwrite: we refuse rather than silently drop
// a hand-edited value.
func addBashHook(settings map[string]any, cmd string) (bool, error) {
	hooks, err := objectAt(settings, "hooks")
	if err != nil {
		return false, err
	}
	if hooks == nil {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	pre, err := arrayAt(hooks, "PreToolUse")
	if err != nil {
		return false, err
	}

	var entry map[string]any
	for _, e := range pre {
		m, ok := e.(map[string]any)
		if !ok {
			return false, fmt.Errorf("has a non-object entry in hooks.PreToolUse")
		}
		if m["matcher"] == "Bash" {
			entry = m
			break
		}
	}
	if entry == nil {
		entry = map[string]any{"matcher": "Bash"}
		pre = append(pre, entry)
	}

	list, err := arrayAt(entry, "hooks")
	if err != nil {
		return false, err
	}
	// A wrapper entry already present is updated in place rather than
	// duplicated: a stale path from an earlier install root would otherwise
	// leave a dangling hook behind a false "already installed".
	for _, h := range list {
		m, ok := h.(map[string]any)
		if !ok {
			return false, fmt.Errorf("has a non-object entry in the Bash matcher's hooks")
		}
		s, _ := m["command"].(string)
		if !strings.HasSuffix(s, "shizo.sh") {
			continue
		}
		if s == cmd {
			return false, nil
		}
		m["command"] = cmd
		m["type"] = "command"
		hooks["PreToolUse"] = pre
		return true, nil
	}
	entry["hooks"] = append(list, map[string]any{"type": "command", "command": cmd})
	hooks["PreToolUse"] = pre
	return true, nil
}

// objectAt / arrayAt read a key that must be absent, null, or the expected
// JSON shape. Anything else is reported so the caller can refuse the write.
func objectAt(m map[string]any, key string) (map[string]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	o, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("has a non-object %q key", key)
	}
	return o, nil
}

func arrayAt(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("has a non-array %q key", key)
	}
	return a, nil
}

func writeSettings(path string, settings map[string]any) error {
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; widen to the usual settings mode before
	// the rename, which lands in the same directory and preserves it.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
