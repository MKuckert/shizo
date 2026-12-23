package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEngine points installExe at a binary path in an empty temp dir, so the
// install materializes its files there. Returns the engine dir.
func fakeEngine(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := installExe
	installExe = func() (string, error) { return filepath.Join(dir, "shizo"), nil }
	t.Cleanup(func() { installExe = old })
	return dir
}

func runInstallIn(t *testing.T, cwd string, args ...string) (int, string, string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	var out, errb bytes.Buffer
	code := runInstall(args, &out, &errb)
	return code, out.String(), errb.String()
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	return m
}

// bashCommands returns the command strings registered under the Bash matcher.
func bashCommands(t *testing.T, m map[string]any) []string {
	t.Helper()
	hooks, _ := m["hooks"].(map[string]any)
	pre, _ := hooks["PreToolUse"].([]any)
	var got []string
	for _, e := range pre {
		em, _ := e.(map[string]any)
		if em["matcher"] != "Bash" {
			continue
		}
		list, _ := em["hooks"].([]any)
		for _, h := range list {
			hm, _ := h.(map[string]any)
			s, _ := hm["command"].(string)
			got = append(got, s)
		}
	}
	return got
}

// assertWrapper checks the materialized wrapper matches the embedded source
// and is executable.
func assertWrapper(t *testing.T, path string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("wrapper not written: %v", err)
	}
	if !bytes.Equal(got, embeddedWrapper) {
		t.Errorf("wrapper content differs from the embedded source (%d bytes)", len(got))
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("wrapper mode = %v, %v; want executable", fi.Mode(), err)
	}
}

func TestInstallUnknownTarget(t *testing.T) {
	for _, args := range [][]string{nil, {"skill"}, {"claude-skill", "agents-skill"}} {
		var out, errb bytes.Buffer
		if code := runInstall(args, &out, &errb); code != 2 ||
			!strings.Contains(errb.String(), "claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill") {
			t.Errorf("%q: code=%d err=%q", args, code, errb.String())
		}
	}
}

func TestInstallHelp(t *testing.T) {
	var out, errb bytes.Buffer
	if code := runInstall([]string{"--help"}, &out, &errb); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out.String(), "shizo install claude-hook") ||
		!strings.Contains(out.String(), "opencode-plugin") ||
		!strings.Contains(out.String(), "shizo install claude-skill") ||
		!strings.Contains(out.String(), "shizo install agents-skill") {
		t.Errorf("stdout = %q", out.String())
	}
}
