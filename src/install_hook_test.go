package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestInstallClaudeHook(t *testing.T) {
	cases := []struct {
		name     string
		existing string // settings.json content; "" = no file
		args     []string
		wantCode int
		wantCmds int    // shizo.sh entries under the Bash matcher
		wantOut  string // substring of stdout
	}{
		{name: "fresh file", args: []string{"claude-hook"}, wantCmds: 1, wantOut: "installed hook"},
		{
			name:     "preserves unrelated keys",
			existing: `{"model":"opus","hooks":{"PostToolUse":[]}}`,
			args:     []string{"claude-hook"},
			wantCmds: 1, wantOut: "installed hook",
		},
		{
			name:     "appends to existing Bash matcher",
			existing: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/other.sh"}]}]}}`,
			args:     []string{"claude-hook"},
			wantCmds: 1, wantOut: "installed hook",
		},
		{
			name:     "idempotent",
			existing: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"{{WRAPPER}}"}]}]}}`,
			args:     []string{"claude-hook"},
			wantCmds: 1, wantOut: "already installed",
		},
		{
			name:     "stale wrapper path updated in place",
			existing: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/old/root/shizo.sh"}]}]}}`,
			args:     []string{"claude-hook"},
			wantCmds: 1, wantOut: "installed hook",
		},
		{
			name:     "non-Bash matcher left alone",
			existing: `{"hooks":{"PreToolUse":[{"matcher":"Write","hooks":[{"type":"command","command":"/w.sh"}]}]}}`,
			args:     []string{"claude-hook"},
			wantCmds: 1, wantOut: "installed hook",
		},
		{
			name:     "non-object hooks refused",
			existing: `{"hooks":"disabled"}`,
			args:     []string{"claude-hook"},
			wantCode: 1,
		},
		{
			name:     "non-array PreToolUse refused",
			existing: `{"hooks":{"PreToolUse":{"matcher":"Bash"}}}`,
			args:     []string{"claude-hook"},
			wantCode: 1,
		},
		{
			name:     "non-array matcher hooks refused",
			existing: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":"nope"}]}}`,
			args:     []string{"claude-hook"},
			wantCode: 1,
		},
		{
			name:     "malformed JSON refused",
			existing: `{not json`,
			args:     []string{"claude-hook"},
			wantCode: 1,
		},
		{name: "missing target", args: nil, wantCode: 2},
		{name: "wrong target", args: []string{"nope"}, wantCode: 2},
		{name: "extra positional", args: []string{"claude-hook", "extra"}, wantCode: 2},
		{name: "mutually exclusive", args: []string{"claude-hook", "--local", "--global"}, wantCode: 2},
		{name: "unknown flag", args: []string{"claude-hook", "--nope"}, wantCode: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := fakeEngine(t)
			wrapper := filepath.Join(engine, "shizo.sh")
			cwd := t.TempDir()
			path := filepath.Join(cwd, ".claude", "settings.json")
			existing := strings.ReplaceAll(tc.existing, "{{WRAPPER}}", wrapper)
			if existing != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			code, out, _ := runInstallIn(t, cwd, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (out=%q)", code, tc.wantCode, out)
			}
			if tc.wantCode != 0 {
				if existing != "" {
					b, _ := os.ReadFile(path)
					if string(b) != existing {
						t.Errorf("settings file was modified on failure")
					}
				}
				return
			}
			if !strings.Contains(out, tc.wantOut) {
				t.Errorf("stdout = %q, want substring %q", out, tc.wantOut)
			}

			m := readJSON(t, path)
			var n int
			for _, c := range bashCommands(t, m) {
				if strings.HasSuffix(c, "shizo.sh") {
					n++
				}
			}
			if n != tc.wantCmds {
				t.Errorf("shizo.sh hooks = %d, want %d (%v)", n, tc.wantCmds, bashCommands(t, m))
			}

			switch tc.name {
			case "preserves unrelated keys":
				if m["model"] != "opus" {
					t.Errorf("unrelated key lost: %v", m)
				}
			case "appends to existing Bash matcher":
				if got := bashCommands(t, m); len(got) != 2 || got[0] != "/other.sh" || got[1] != wrapper {
					t.Errorf("Bash hooks = %v", got)
				}
			case "stale wrapper path updated in place":
				if got := bashCommands(t, m); len(got) != 1 || got[0] != wrapper {
					t.Errorf("Bash hooks = %v, want only the fresh wrapper path", got)
				}
			case "non-Bash matcher left alone":
				hooks, _ := m["hooks"].(map[string]any)
				pre, _ := hooks["PreToolUse"].([]any)
				if len(pre) != 2 {
					t.Fatalf("PreToolUse = %v, want the Write entry plus a new Bash entry", pre)
				}
				if first, _ := pre[0].(map[string]any); first["matcher"] != "Write" {
					t.Errorf("Write matcher clobbered: %v", pre[0])
				}
			}
		})
	}
}

func TestInstallTargetPaths(t *testing.T) {
	for _, tc := range []struct {
		flag, rel string
	}{
		{"--project", ".claude/settings.json"},
		{"--local", ".claude/settings.local.json"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			fakeEngine(t)
			cwd := t.TempDir()
			if code, _, errs := runInstallIn(t, cwd, "claude-hook", tc.flag); code != 0 {
				t.Fatalf("exit = %d: %s", code, errs)
			}
			if _, err := os.Stat(filepath.Join(cwd, filepath.FromSlash(tc.rel))); err != nil {
				t.Errorf("%s not written: %v", tc.rel, err)
			}
		})
	}

	t.Run("--global", func(t *testing.T) {
		fakeEngine(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		if code, _, errs := runInstallIn(t, t.TempDir(), "claude-hook", "--global"); code != 0 {
			t.Fatalf("exit = %d: %s", code, errs)
		}
		if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); err != nil {
			t.Errorf("global settings not written: %v", err)
		}
	})
}

// A missing wrapper is written from the embedded source (executable) before
// the hook is registered — no source file on disk is required.
func TestInstallMaterializesWrapper(t *testing.T) {
	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	cwd := t.TempDir()

	code, out, errb := runInstallIn(t, cwd, "claude-hook")
	if code != 0 || !strings.Contains(out, "installed hook") {
		t.Fatalf("exit = %d out=%q err=%q", code, out, errb)
	}
	got, err := os.ReadFile(wrapper)
	if err != nil {
		t.Fatalf("wrapper not written: %v", err)
	}
	if !bytes.Equal(got, embeddedWrapper) {
		t.Errorf("wrapper content differs from the embedded source (%d bytes)", len(got))
	}
	if fi, err := os.Stat(wrapper); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("wrapper mode = %v, want executable", fi.Mode())
	}

	m := readJSON(t, filepath.Join(cwd, ".claude", "settings.json"))
	if got := bashCommands(t, m); len(got) != 1 || got[0] != wrapper {
		t.Errorf("Bash hooks = %v, want [%s]", got, wrapper)
	}
}

// A restrictive umask must not strip the exec bit from the materialized
// wrapper: WriteFile's mode is umask-masked, so install chmods it back.
func TestInstallMaterializesWrapperUmask(t *testing.T) {
	umask := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(umask) })

	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	code, out, errb := runInstallIn(t, t.TempDir(), "claude-hook")
	if code != 0 || !strings.Contains(out, "installed hook") {
		t.Fatalf("exit = %d out=%q err=%q", code, out, errb)
	}
	if fi, err := os.Stat(wrapper); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("wrapper mode = %v, %v; want executable despite umask 077", fi.Mode(), err)
	}
}

// A wrapper that differs from the embedded source is refused, never
// overwritten: an operator may have patched it.
func TestInstallDivergentWrapperRefused(t *testing.T) {
	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n# patched\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()

	code, _, errb := runInstallIn(t, cwd, "claude-hook")
	if code != 1 || !strings.Contains(errb, "differs from the wrapper") {
		t.Fatalf("exit = %d, stderr = %q", code, errb)
	}
	if b, _ := os.ReadFile(wrapper); string(b) != "#!/bin/sh\n# patched\n" {
		t.Errorf("divergent wrapper was modified: %q", b)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".claude", "settings.json")); err == nil {
		t.Error("settings file written despite divergent wrapper")
	}
}

func TestBrewOptDir(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"/opt/homebrew/Cellar/shizo/0.6/bin", "/opt/homebrew/opt/shizo/bin"},
		{"/home/linuxbrew/.linuxbrew/Cellar/shizo/1.2_1/bin", "/home/linuxbrew/.linuxbrew/opt/shizo/bin"},
		{"/opt/homebrew/bin", ""},
		{"/Users/x/.shizo/engine", ""},
		{"/opt/homebrew/Cellar/shizo/0.6/libexec", ""},
		{"/x/Cellar/bin", ""},
	} {
		if got := brewOptDir(tc.in); got != tc.want {
			t.Errorf("brewOptDir(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A brew keg resolves to the opt link only when that link points back at the
// running keg; a missing, stale (other version), or non-link opt dir keeps
// the keg dir, so we never register a wrapper that is not ours.
func TestExeDirBrewKeg(t *testing.T) {
	prefix := t.TempDir()
	if r, err := filepath.EvalSymlinks(prefix); err == nil {
		prefix = r
	}
	mkKeg := func(ver string) string {
		bin := filepath.Join(prefix, "Cellar", "shizo", ver, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		for f, b := range map[string][]byte{"shizo": []byte("#!/bin/sh\n"), "shizo.sh": embeddedWrapper} {
			if err := os.WriteFile(filepath.Join(bin, f), b, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return bin
	}
	keg := mkKeg("0.6")
	mkKeg("0.7")
	old := installExe
	installExe = func() (string, error) { return filepath.Join(keg, "shizo"), nil }
	t.Cleanup(func() { installExe = old })

	optDir := filepath.Join(prefix, "opt")
	optLink := filepath.Join(optDir, "shizo")
	if err := os.MkdirAll(optDir, 0o755); err != nil {
		t.Fatal(err)
	}
	reset := func() {
		if err := os.RemoveAll(optLink); err != nil {
			t.Fatal(err)
		}
	}
	optBin := filepath.Join(optLink, "bin")

	for _, tc := range []struct {
		name  string
		setup func()
		want  string
	}{
		{"no opt link", func() {}, keg},
		{"opt -> other version", func() {
			if err := os.Symlink("../Cellar/shizo/0.7", optLink); err != nil {
				t.Fatal(err)
			}
		}, keg},
		{"opt is a plain dir", func() {
			if err := os.MkdirAll(optBin, 0o755); err != nil {
				t.Fatal(err)
			}
		}, keg},
		{"opt -> this keg", func() {
			if err := os.Symlink("../Cellar/shizo/0.6", optLink); err != nil {
				t.Fatal(err)
			}
		}, optBin},
	} {
		reset()
		tc.setup()
		if got, err := exeDir(); err != nil || got != tc.want {
			t.Errorf("%s: exeDir() = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	if got, err := ensureWrapper(); err != nil || got != filepath.Join(optBin, "shizo.sh") {
		t.Errorf("ensureWrapper() = %q, %v", got, err)
	}
}
