package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var installExe = os.Executable

func installClaudeHook(path string) (string, error) {
	cmd, err := ensureWrapper()
	if err != nil {
		return "", err
	}
	settings, err := readSettings(path)
	if err != nil {
		return "", err
	}
	changed, err := addBashHook(settings, cmd)
	if err != nil {
		return "", fmt.Errorf("%s %w — fix or move it first", path, err)
	}
	if !changed {
		return alreadyInstalled, nil
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	return "installed hook", atomicWrite(path, append(b, '\n'), 0o644)
}

func ensureWrapper() (string, error) {
	dir, err := exeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "shizo.sh")
	doing := "read wrapper %s"
	cur, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		doing = "write wrapper %s"
		err = atomicWrite(p, embeddedWrapper, 0o755)
	} else if err == nil {
		if !bytes.Equal(cur, embeddedWrapper) {
			return "", fmt.Errorf("%s differs from the wrapper built into this binary — review and remove it first", p)
		}
		if fi, statErr := os.Stat(p); statErr == nil && fi.Mode().Perm()&0o100 == 0 {
			doing = "make wrapper %s executable"
			err = os.Chmod(p, 0o755)
		}
	}
	if err != nil {
		return "", fmt.Errorf("cannot "+doing+": %w", p, err)
	}
	return p, nil
}

// A brew keg dir is swapped for its version-independent opt link, so a
// registered hook survives `brew upgrade` + `brew cleanup`.
func exeDir() (string, error) {
	exe, err := installExe()
	if err != nil {
		return "", fmt.Errorf("cannot locate the shizo binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	if opt := brewOptDir(dir); opt != "" {
		if r, err := filepath.EvalSymlinks(opt); err == nil && r == dir {
			return opt, nil
		}
	}
	return dir, nil
}

func brewOptDir(dir string) string {
	if filepath.Base(dir) != "bin" {
		return ""
	}
	keg := filepath.Dir(dir)
	formula := filepath.Dir(keg)
	cellar := filepath.Dir(formula)
	if filepath.Base(cellar) != "Cellar" {
		return ""
	}
	return filepath.Join(filepath.Dir(cellar), "opt", filepath.Base(formula), "bin")
}

func readSettings(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var settings map[string]any
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &settings); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON (%v) — fix or move it first", path, err)
		}
	}
	if settings == nil { // no file, an empty one, or JSON null
		settings = map[string]any{}
	}
	return settings, nil
}

func addBashHook(settings map[string]any, cmd string) (changed bool, err error) {
	hooks, err := valueAt[map[string]any](settings, "hooks", "object")
	if err != nil {
		return false, err
	}
	if hooks == nil {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	pre, err := valueAt[[]any](hooks, "PreToolUse", "array")
	if err != nil {
		return false, err
	}
	entry, err := findObject(pre, "hooks.PreToolUse", func(m map[string]any) bool { return m["matcher"] == "Bash" })
	if err != nil {
		return false, err
	}
	if entry == nil {
		entry = map[string]any{"matcher": "Bash"}
		hooks["PreToolUse"] = append(pre, entry)
	}

	list, err := valueAt[[]any](entry, "hooks", "array")
	if err != nil {
		return false, err
	}
	hook, err := findObject(list, "the Bash matcher's hooks", func(m map[string]any) bool {
		s, _ := m["command"].(string)
		return strings.HasSuffix(s, "shizo.sh")
	})
	if err != nil {
		return false, err
	}
	if hook == nil {
		hook = map[string]any{}
		entry["hooks"] = append(list, hook)
	}
	if hook["command"] == cmd {
		return false, nil
	}
	hook["type"], hook["command"] = "command", cmd
	return true, nil
}

// valueAt treats null like a missing key.
func valueAt[T any](m map[string]any, key, kind string) (T, error) {
	v, ok := m[key].(T)
	if !ok && m[key] != nil {
		return v, fmt.Errorf("has a non-%s %q key", kind, key)
	}
	return v, nil
}

func findObject(list []any, where string, match func(map[string]any) bool) (map[string]any, error) {
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, errors.New("has a non-object entry in " + where)
		}
		if match(m) {
			return m, nil
		}
	}
	return nil, nil
}
