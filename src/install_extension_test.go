package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
