package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	shizo "shizo"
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

// The extension is copied as a regular file (never a symlink) with the
// rendered content (the materialized wrapper path written in); re-running is
// a no-op.
func TestInstallPiExtension(t *testing.T) {
	engine := fakeEngine(t)
	want, err := renderExtension(embeddedPiExtension, filepath.Join(engine, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	proj, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		name, target string
		args         []string
	}{
		{"project default", filepath.Join(proj, ".pi", "extensions", "shizo.ts"), []string{"pi-extension"}},
		{"project flag", filepath.Join(proj, ".pi", "extensions", "shizo.ts"), []string{"pi-extension", "--project"}},
		{"global", filepath.Join(home, ".pi", "agent", "extensions", "shizo.ts"), []string{"pi-extension", "--global"}},
	}
	for _, c := range cases {
		os.RemoveAll(filepath.Join(proj, ".pi"))
		os.RemoveAll(filepath.Join(home, ".pi"))
		code, out, errb := runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "installed pi extension") {
			t.Fatalf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
		}
		fi, err := os.Lstat(c.target)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s: target = %v, %v; want a regular file", c.name, fi.Mode(), err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: mode = %v, want 0644", c.name, fi.Mode())
		}
		if got, err := os.ReadFile(c.target); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: content differs from the rendered extension: %v", c.name, err)
		}
		code, out, _ = runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "already installed") {
			t.Errorf("%s rerun: code=%d out=%q", c.name, code, out)
		}
	}
}

// The extension spawns the wrapper on every bash call, so a pi install
// materializes it next to the binary — including when the extension itself is
// already installed (a bare release binary must self-install completely).
func TestInstallPiExtensionMaterializesWrapper(t *testing.T) {
	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	code, out, errb := runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	assertWrapper(t, wrapper)

	// Re-run: the extension is already installed, but the wrapper must still
	// be ensured.
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "already installed") {
		t.Fatalf("rerun: code=%d out=%q", code, out)
	}
	assertWrapper(t, wrapper)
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

// A divergent wrapper blocks the pi install too (ensureWrapper runs first):
// exit 1 and no extension written.
func TestInstallPiExtensionDivergentWrapperRefused(t *testing.T) {
	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n# patched\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	code, _, errb := runInstallIn(t, proj, "pi-extension")
	if code != 1 || !strings.Contains(errb, "differs from the wrapper") {
		t.Fatalf("exit = %d, stderr = %q", code, errb)
	}
	if _, err := os.Stat(filepath.Join(proj, ".pi", "extensions", "shizo.ts")); err == nil {
		t.Error("extension written despite divergent wrapper")
	}
}

// If the binary moved since a previous install, the installed extension's
// wrapper path is updated in place rather than refused; a hand edit is not a
// previous render and is still refused.
func TestInstallPiExtensionUpdatesMovedBinary(t *testing.T) {
	fakeEngine(t) // first root
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(proj, ".pi", "extensions", "shizo.ts")

	code, out, errb := runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}

	engineB := fakeEngine(t) // installExe now points at a second root
	want, err := renderExtension(embeddedPiExtension, filepath.Join(engineB, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}

	code, out, errb = runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("rerun: code=%d out=%q err=%q", code, out, errb)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, want) {
		t.Errorf("content not updated to the new wrapper path: %v", err)
	}

	// A hand edit is not a previous render: refused, never overwritten.
	got, _ := os.ReadFile(target)
	got[len(got)-1] = 'x'
	if err := os.WriteFile(target, got, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errb = runInstallIn(t, proj, "pi-extension")
	if code != 1 || !strings.Contains(errb, "different content") {
		t.Errorf("hand edit: code=%d err=%q", code, errb)
	}
	if b, _ := os.ReadFile(target); !bytes.Equal(b, got) {
		t.Error("hand-edited extension was overwritten")
	}
}

// A previous render behind a symlink (an older install left the symlink in
// place, the binary moved) is updated in place: the rename replaces the
// symlink with a regular file, leaving its upstream untouched.
func TestInstallPiExtensionUpdatesSymlinkedRender(t *testing.T) {
	engineA := fakeEngine(t)
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(proj, ".pi", "extensions", "shizo.ts")

	wantA, err := renderExtension(embeddedPiExtension, filepath.Join(engineA, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	upstream := t.TempDir() + "/shizo.ts"
	if err := os.WriteFile(upstream, wantA, 0o644); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(target), 0o755)
	if err := os.Symlink(upstream, target); err != nil {
		t.Fatal(err)
	}

	engineB := fakeEngine(t) // the binary moved to a second root
	wantB, err := renderExtension(embeddedPiExtension, filepath.Join(engineB, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}

	code, out, errb := runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("target = %v, %v; want a regular file", fi.Mode(), err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, wantB) {
		t.Errorf("content not updated to the new wrapper path: %v", err)
	}
	if b, err := os.ReadFile(upstream); err != nil || !bytes.Equal(b, wantA) {
		t.Errorf("symlink upstream was modified: %v", err)
	}
}

// A render carries the JSON-quoted wrapper path and the source's own hash, keeps
// the SHIZO_HOOK override, and is recognized by its checksum marker; the raw
// source, an edit anywhere, or another marker format is not a render.
func TestRenderExtension(t *testing.T) {
	for name, src := range map[string][]byte{
		"pi": embeddedPiExtension, "opencode": embeddedOpencodePlugin,
	} {
		t.Run(name, func(t *testing.T) {
			for _, p := range []string{
				"/home/u/.shizo/engine/shizo.sh",
				`/tmp/we"ird\path/shizo.sh`,
			} {
				r, err := renderExtension(src, p)
				if err != nil {
					t.Fatal(err)
				}
				quoted, _ := json.Marshal(p)
				for _, want := range []string{
					"process.env.SHIZO_HOOK ?? " + string(quoted) + ";",
					`const SOURCE = "` + sourceHash(src) + `";`,
				} {
					if !strings.Contains(string(r), want) {
						t.Errorf("render lacks %q", want)
					}
				}
				if !isExtensionRender(r) {
					t.Error("render not recognized")
				}
				for name, b := range map[string][]byte{
					"unrendered source": src,
					"prepended":         append([]byte("x"), r...),
					"appended":          append(append([]byte{}, r...), "x\n"...),
					"body edited":       bytes.Replace(r, []byte("spawn"), []byte("Spawn"), 1),
					"skill render":      renderSkill(src),
				} {
					if isExtensionRender(b) {
						t.Errorf("%s recognized as a render", name)
					}
				}
			}
			if _, err := renderExtension(bytes.Replace(src, []byte(sourcePlaceholder), nil, 1), "/x"); err == nil {
				t.Error("missing source placeholder accepted")
			}
		})
	}
}

// After an upgrade that changed the source, a re-run updates an untouched older
// render in place, in both scopes; the same file with a hand edit is refused.
func TestInstallExtensionUpdatesOlderRender(t *testing.T) {
	for _, tc := range []struct {
		target, project, global string
		src                     []byte
	}{
		{"pi-extension", ".pi/extensions/shizo.ts", ".pi/agent/extensions/shizo.ts", embeddedPiExtension},
		{"opencode-plugin", ".opencode/plugins/shizo.js", ".config/opencode/plugins/shizo.js", embeddedOpencodePlugin},
	} {
		for _, scope := range []string{"--project", "--global"} {
			t.Run(tc.target+scope, func(t *testing.T) {
				engine := fakeEngine(t)
				proj, home := t.TempDir(), t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("XDG_CONFIG_HOME", "")
				file := filepath.Join(proj, tc.project)
				if scope == "--global" {
					file = filepath.Join(home, tc.global)
				}
				wrapper := filepath.Join(engine, "shizo.sh")
				older, err := renderExtension(append([]byte("// older source\n"), tc.src...), wrapper)
				if err != nil {
					t.Fatal(err)
				}
				want, err := renderExtension(tc.src, wrapper)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}

				edited := bytes.Replace(older, []byte("older"), []byte("edited"), 1)
				if err := os.WriteFile(file, edited, 0o644); err != nil {
					t.Fatal(err)
				}
				code, _, errb := runInstallIn(t, proj, tc.target, scope)
				if code != 1 || !strings.Contains(errb, "different content") {
					t.Errorf("hand edit: code=%d err=%q", code, errb)
				}
				if got, _ := os.ReadFile(file); !bytes.Equal(got, edited) {
					t.Error("hand-edited older render was overwritten")
				}

				if err := os.WriteFile(file, older, 0o644); err != nil {
					t.Fatal(err)
				}
				code, out, errb := runInstallIn(t, proj, tc.target, scope)
				if code != 0 || !strings.Contains(out, "installed ") {
					t.Fatalf("code=%d out=%q err=%q", code, out, errb)
				}
				if got, _ := os.ReadFile(file); !bytes.Equal(got, want) {
					t.Error("older render not updated to the current source")
				}
			})
		}
	}
}

// A stale symlink from an older install pointing at identical content is
// migrated to a regular file so it cannot dangle once engine/shizo-pi.ts is
// gone.
func TestInstallPiExtensionMigratesStaleSymlink(t *testing.T) {
	engine := fakeEngine(t)
	want, err := renderExtension(embeddedPiExtension, filepath.Join(engine, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(proj, ".pi", "extensions", "shizo.ts")
	upstream := t.TempDir() + "/old.shizo.ts"
	if err := os.WriteFile(upstream, want, 0o644); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(target), 0o755)
	if err := os.Symlink(upstream, target); err != nil {
		t.Fatal(err)
	}

	code, out, errb := runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("target = %v, %v; want a regular file", fi.Mode(), err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, want) {
		t.Errorf("content differs from the rendered extension: %v", err)
	}
	// The temp-file rename must leave no residue next to the extension.
	if entries, err := os.ReadDir(filepath.Dir(target)); err != nil || len(entries) != 1 || entries[0].Name() != "shizo.ts" {
		t.Errorf("extension dir = %v, %v; want only shizo.ts", entries, err)
	}
}

// A broken symlink (its upstream engine/shizo-pi.ts is gone) is replaced by
// the regular copy.
func TestInstallPiExtensionReplacesDanglingSymlink(t *testing.T) {
	engine := fakeEngine(t)
	want, err := renderExtension(embeddedPiExtension, filepath.Join(engine, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(proj, ".pi", "extensions", "shizo.ts")
	os.MkdirAll(filepath.Dir(target), 0o755)
	if err := os.Symlink("/nonexistent/engine/shizo-pi.ts", target); err != nil {
		t.Fatal(err)
	}

	code, out, errb := runInstallIn(t, proj, "pi-extension")
	if code != 0 || !strings.Contains(out, "installed pi extension") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("target = %v, %v; want a regular file", fi.Mode(), err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, want) {
		t.Errorf("content differs from the rendered extension: %v", err)
	}
}

func TestInstallPiExtensionRefusals(t *testing.T) {
	fakeEngine(t)
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	if code, _, _ := runInstallIn(t, proj, "pi-extension", "--local"); code != 2 {
		t.Errorf("--local: code=%d, want 2", code)
	}

	target := filepath.Join(proj, ".pi", "extensions", "shizo.ts")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte("mine"), 0o644)
	code, _, errb := runInstallIn(t, proj, "pi-extension")
	if code != 1 || !strings.Contains(errb, "already exists with different content") {
		t.Errorf("existing file: code=%d err=%q", code, errb)
	}
	if b, _ := os.ReadFile(target); string(b) != "mine" {
		t.Errorf("existing file was overwritten: %q", b)
	}

	// A directory at the target is refused, never written into.
	proj2 := t.TempDir()
	dirTarget := filepath.Join(proj2, ".pi", "extensions", "shizo.ts")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errb = runInstallIn(t, proj2, "pi-extension")
	if code != 1 || !strings.Contains(errb, "already exists") {
		t.Errorf("directory target: code=%d err=%q", code, errb)
	}
	if entries, err := os.ReadDir(dirTarget); err != nil || len(entries) != 0 {
		t.Errorf("directory target modified: %v, %v", entries, err)
	}
}

// The plugin is copied as a regular file (never a symlink) with the rendered
// content (the materialized wrapper path written in); re-running is a no-op.
func TestInstallOpencodePlugin(t *testing.T) {
	engine := fakeEngine(t)
	want, err := renderExtension(embeddedOpencodePlugin, filepath.Join(engine, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	proj, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "") // pin the $HOME/.config fallback

	cases := []struct {
		name, target string
		args         []string
	}{
		{"project default", filepath.Join(proj, ".opencode", "plugins", "shizo.js"), []string{"opencode-plugin"}},
		{"project flag", filepath.Join(proj, ".opencode", "plugins", "shizo.js"), []string{"opencode-plugin", "--project"}},
		{"global", filepath.Join(home, ".config", "opencode", "plugins", "shizo.js"), []string{"opencode-plugin", "--global"}},
	}
	for _, c := range cases {
		os.RemoveAll(filepath.Join(proj, ".opencode"))
		os.RemoveAll(filepath.Join(home, ".config", "opencode"))
		code, out, errb := runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "installed opencode plugin") {
			t.Fatalf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
		}
		fi, err := os.Lstat(c.target)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s: target = %v, %v; want a regular file", c.name, fi.Mode(), err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: mode = %v, want 0644", c.name, fi.Mode())
		}
		if got, err := os.ReadFile(c.target); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: content differs from the rendered plugin: %v", c.name, err)
		}
		code, out, _ = runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "already installed") {
			t.Errorf("%s rerun: code=%d out=%q", c.name, code, out)
		}
	}
}

// The plugin spawns the wrapper on every shell call, so an opencode install
// materializes it next to the binary — including when the plugin itself is
// already installed (a bare release binary must self-install completely).
// OpenCode resolves its global config root from $XDG_CONFIG_HOME when set;
// installing under $HOME/.config there would leave the plugin undiscovered
// and the gate silently inactive (packages/util/src/global-roots.ts).
func TestInstallOpencodePluginXDGConfigHome(t *testing.T) {
	fakeEngine(t)
	proj, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir()) // must not be consulted for the global path
	t.Setenv("XDG_CONFIG_HOME", xdg)

	target := filepath.Join(xdg, "opencode", "plugins", "shizo.js")
	code, out, errb := runInstallIn(t, proj, "opencode-plugin", "--global")
	if code != 0 || !strings.Contains(out, "installed opencode plugin") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	if fi, err := os.Lstat(target); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("target = %v, %v; want a regular file under XDG_CONFIG_HOME", fi.Mode(), err)
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), ".config", "opencode", "plugins", "shizo.js")); !os.IsNotExist(err) {
		t.Errorf("also installed under $HOME/.config: %v", err)
	}
}

func TestInstallOpencodePluginMaterializesWrapper(t *testing.T) {
	engine := fakeEngine(t)
	wrapper := filepath.Join(engine, "shizo.sh")
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	code, out, errb := runInstallIn(t, proj, "opencode-plugin")
	if code != 0 || !strings.Contains(out, "installed opencode plugin") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}
	assertWrapper(t, wrapper)

	// Re-run: the plugin is already installed, but the wrapper must still be
	// ensured.
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runInstallIn(t, proj, "opencode-plugin")
	if code != 0 || !strings.Contains(out, "already installed") {
		t.Fatalf("rerun: code=%d out=%q", code, out)
	}
	assertWrapper(t, wrapper)
}

// If the binary moved since a previous opencode install, the installed
// plugin's wrapper path is updated in place rather than refused; a hand edit
// is not a previous render and is still refused.
func TestInstallOpencodePluginUpdatesMovedBinary(t *testing.T) {
	fakeEngine(t) // first root
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(proj, ".opencode", "plugins", "shizo.js")

	code, out, errb := runInstallIn(t, proj, "opencode-plugin")
	if code != 0 || !strings.Contains(out, "installed opencode plugin") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errb)
	}

	engineB := fakeEngine(t) // installExe now points at a second root
	want, err := renderExtension(embeddedOpencodePlugin, filepath.Join(engineB, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}

	code, out, errb = runInstallIn(t, proj, "opencode-plugin")
	if code != 0 || !strings.Contains(out, "installed opencode plugin") {
		t.Fatalf("rerun: code=%d out=%q err=%q", code, out, errb)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, want) {
		t.Errorf("content not updated to the new wrapper path: %v", err)
	}

	// A hand edit is not a previous render: refused, never overwritten.
	got, _ := os.ReadFile(target)
	got[len(got)-1] = 'x'
	if err := os.WriteFile(target, got, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errb = runInstallIn(t, proj, "opencode-plugin")
	if code != 1 || !strings.Contains(errb, "different content") {
		t.Errorf("hand edit: code=%d err=%q", code, errb)
	}
	if b, _ := os.ReadFile(target); !bytes.Equal(b, got) {
		t.Error("hand-edited plugin was overwritten")
	}
}

func TestInstallOpencodePluginRefusals(t *testing.T) {
	fakeEngine(t)
	proj := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	if code, _, _ := runInstallIn(t, proj, "opencode-plugin", "--local"); code != 2 {
		t.Errorf("--local: code=%d, want 2", code)
	}

	target := filepath.Join(proj, ".opencode", "plugins", "shizo.js")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte("mine"), 0o644)
	code, _, errb := runInstallIn(t, proj, "opencode-plugin")
	if code != 1 || !strings.Contains(errb, "already exists with different content") {
		t.Errorf("existing file: code=%d err=%q", code, errb)
	}
	if b, _ := os.ReadFile(target); string(b) != "mine" {
		t.Errorf("existing file was overwritten: %q", b)
	}

	// A directory at the target is refused, never written into.
	proj2 := t.TempDir()
	dirTarget := filepath.Join(proj2, ".opencode", "plugins", "shizo.js")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errb = runInstallIn(t, proj2, "opencode-plugin")
	if code != 1 || !strings.Contains(errb, "already exists") {
		t.Errorf("directory target: code=%d err=%q", code, errb)
	}
	if entries, err := os.ReadDir(dirTarget); err != nil || len(entries) != 0 {
		t.Errorf("directory target modified: %v, %v", entries, err)
	}
}

// Both skill targets × both scopes write the rendered skill as a regular 0644
// file; re-running is a no-op. No wrapper is materialized for a skill.
func TestInstallSkill(t *testing.T) {
	engine := fakeEngine(t)
	want := renderSkill(shizo.Skill)
	proj, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		name, target string
		args         []string
	}{
		{"claude default", filepath.Join(proj, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill"}},
		{"claude project", filepath.Join(proj, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill", "--project"}},
		{"claude global", filepath.Join(home, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill", "--global"}},
		{"agents default", filepath.Join(proj, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill"}},
		{"agents project", filepath.Join(proj, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill", "--project"}},
		{"agents global", filepath.Join(home, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill", "--global"}},
	}
	for _, c := range cases {
		for _, d := range []string{proj, home} {
			os.RemoveAll(filepath.Join(d, ".claude"))
			os.RemoveAll(filepath.Join(d, ".agents"))
		}
		code, out, errb := runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "installed skill -> ") {
			t.Fatalf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
		}
		fi, err := os.Lstat(c.target)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o644 {
			t.Fatalf("%s: target = %v, %v; want a regular 0644 file", c.name, fi, err)
		}
		if got, err := os.ReadFile(c.target); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: content differs from the rendered skill: %v", c.name, err)
		}
		code, out, _ = runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "already installed -> ") {
			t.Errorf("%s rerun: code=%d out=%q", c.name, code, out)
		}
	}
	if _, err := os.Lstat(filepath.Join(engine, "shizo.sh")); !os.IsNotExist(err) {
		t.Errorf("skill install materialized a wrapper: %v", err)
	}
}

// An untouched render from an older shizo (valid marker, other content) is
// updated; a hand edit, a file without marker, a symlink, or a directory is
// refused and left as is. --local is a usage error.
func TestInstallSkillUpdateAndRefusals(t *testing.T) {
	fakeEngine(t)
	t.Setenv("HOME", t.TempDir())
	rel := filepath.Join(".agents", "skills", "shizo", "SKILL.md")

	for _, target := range []string{"claude-skill", "agents-skill"} {
		code, _, errb := runInstallIn(t, t.TempDir(), target, "--local")
		if code != 2 || !strings.Contains(errb, target+" has no --local scope") {
			t.Errorf("%s --local: code=%d err=%q", target, code, errb)
		}
	}

	stale := renderSkill([]byte("---\nname: shizo\n---\nold skill\n"))
	handEdited := bytes.Replace(renderSkill(shizo.Skill), []byte("shizo"), []byte("shizO"), 1)
	cases := []struct {
		name    string
		setup   func(target string)
		code    int
		out     string // stdout (code 0) or stderr (code 1) substring
		updated bool   // target holds the fresh render afterwards
	}{
		{"stale render", func(p string) { os.WriteFile(p, stale, 0o644) }, 0, "updated skill -> ", true},
		{"hand edited", func(p string) { os.WriteFile(p, handEdited, 0o644) }, 1, "already exists with different content — remove or move it first", false},
		{"no marker", func(p string) { os.WriteFile(p, shizo.Skill, 0o644) }, 1, "already exists with different content", false},
		{"symlink", func(p string) {
			real := filepath.Join(filepath.Dir(p), "real.md")
			os.WriteFile(real, renderSkill(shizo.Skill), 0o644)
			os.Symlink(real, p)
		}, 1, "is not a regular file — remove or move it first", false},
		{"directory", func(p string) { os.Mkdir(p, 0o755) }, 1, "is not a regular file", false},
	}
	for _, c := range cases {
		proj := t.TempDir()
		target := filepath.Join(proj, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		c.setup(target)
		before, _ := os.Lstat(target)
		beforeBytes, _ := os.ReadFile(target)

		code, out, errb := runInstallIn(t, proj, "agents-skill")
		msg := out
		if c.code != 0 {
			msg = errb
		}
		if code != c.code || !strings.Contains(msg, c.out) {
			t.Errorf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
			continue
		}
		after, err := os.Lstat(target)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.updated {
			if got, _ := os.ReadFile(target); !bytes.Equal(got, renderSkill(shizo.Skill)) {
				t.Errorf("%s: not updated to the fresh render", c.name)
			}
			continue
		}
		afterBytes, _ := os.ReadFile(target)
		if after.Mode() != before.Mode() || !bytes.Equal(afterBytes, beforeBytes) {
			t.Errorf("%s: refused target was modified", c.name)
		}
	}
}

func TestSkillMarker(t *testing.T) {
	body := []byte("---\nname: x\n---\nhello\n")
	r := renderSkill(body)
	badMarker := append([]byte{}, r...)
	if i := len(badMarker) - len(" -->\n") - 1; badMarker[i] == '0' {
		badMarker[i] = '1'
	} else {
		badMarker[i] = '0'
	}
	if !bytes.HasPrefix(r, body) || !bytes.HasSuffix(r, []byte(" -->\n")) {
		t.Fatalf("render = %q", r)
	}
	if !bytes.Equal(renderSkill([]byte("a")), renderSkill([]byte("a\n"))) {
		t.Error("missing trailing newline not normalized")
	}
	for _, c := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"render", r, true},
		{"embedded render", renderSkill(shizo.Skill), true},
		{"empty-body render", renderSkill(nil), true},
		{"empty", nil, false},
		{"no marker", body, false},
		{"body edited", bytes.Replace(r, []byte("hello"), []byte("hellO"), 1), false},
		{"marker edited", badMarker, false},
		{"marker without newline", r[:len(r)-1], false},
		{"text after marker", append(append([]byte{}, r...), "x\n"...), false},
		{"marker twice", append(append([]byte{}, r...), r[len(body):]...), false},
	} {
		if got := isSkillRender(c.b); got != c.want {
			t.Errorf("%s: isSkillRender = %v, want %v", c.name, got, c.want)
		}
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
