package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	shizo "shizo"
	"shizo/src/testenv"
)

func newInstall(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	t.Setenv("XDG_CONFIG_HOME", "")
	f.engine("engine")
	return f
}

func (f *fixture) engine(name string) string {
	dir := filepath.Join(f.Root, name)
	testenv.Swap(f.T, &installExe, func() (string, error) { return filepath.Join(dir, "shizo"), nil })
	return filepath.Join(dir, "shizo.sh")
}

func (f *fixture) checkWrapper(path string) {
	f.Helper()
	if testenv.ReadFile(f.T, path) != string(embeddedWrapper) {
		f.Error("wrapper content differs from the embedded source")
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o100 == 0 {
		f.Errorf("wrapper mode = %v, %v; want executable", fi.Mode(), err)
	}
}

func rendered(t *testing.T, target, wrapper string) (now, older string) {
	t.Helper()
	src := map[string][]byte{"pi-extension": embeddedPiExtension, "opencode-plugin": embeddedOpencodePlugin}[target]
	if src == nil {
		return string(renderSkill(shizo.Skill)), string(renderSkill([]byte("---\nname: shizo\n---\n// older source\n")))
	}
	a, err := renderExtension(src, wrapper)
	if err != nil {
		t.Fatal(err)
	}
	b, err := renderExtension(append([]byte("// older source\n"), src...), wrapper)
	if err != nil {
		t.Fatal(err)
	}
	return string(a), string(b)
}

func filesIn(t *testing.T, dirs ...string) (files []string) {
	t.Helper()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestInstall(t *testing.T) {
	for _, c := range []struct{ target, flag, xdg, path, done string }{
		{"claude-hook", "", "", "$PROJ/.claude/settings.json", "installed hook"},
		{"claude-hook", "--project", "", "$PROJ/.claude/settings.json", "installed hook"},
		{"claude-hook", "--local", "", "$PROJ/.claude/settings.local.json", "installed hook"},
		{"claude-hook", "--global", "", "$HOME/.claude/settings.json", "installed hook"},
		{"pi-extension", "", "", "$PROJ/.pi/extensions/shizo.ts", "installed pi extension"},
		{"pi-extension", "--project", "", "$PROJ/.pi/extensions/shizo.ts", "installed pi extension"},
		{"pi-extension", "--global", "", "$HOME/.pi/agent/extensions/shizo.ts", "installed pi extension"},
		{"opencode-plugin", "", "", "$PROJ/.opencode/plugins/shizo.js", "installed opencode plugin"},
		{"opencode-plugin", "--project", "", "$PROJ/.opencode/plugins/shizo.js", "installed opencode plugin"},
		{"opencode-plugin", "--global", "", "$HOME/.config/opencode/plugins/shizo.js", "installed opencode plugin"},
		// OpenCode resolves its global config root from $XDG_CONFIG_HOME when set;
		// installing under $HOME/.config there would leave the plugin undiscovered
		// and the gate silently inactive (packages/util/src/global-roots.ts).
		{"opencode-plugin", "--global", "$HOME/xdg", "$HOME/xdg/opencode/plugins/shizo.js", "installed opencode plugin"},
		{"claude-skill", "", "", "$PROJ/.claude/skills/shizo/SKILL.md", "installed skill"},
		{"claude-skill", "--project", "", "$PROJ/.claude/skills/shizo/SKILL.md", "installed skill"},
		{"claude-skill", "--global", "", "$HOME/.claude/skills/shizo/SKILL.md", "installed skill"},
		{"agents-skill", "", "", "$PROJ/.agents/skills/shizo/SKILL.md", "installed skill"},
		{"agents-skill", "--project", "", "$PROJ/.agents/skills/shizo/SKILL.md", "installed skill"},
		{"agents-skill", "--global", "", "$HOME/.agents/skills/shizo/SKILL.md", "installed skill"},
	} {
		t.Run(c.target+c.flag+c.xdg, func(t *testing.T) {
			f := newInstall(t)
			t.Setenv("XDG_CONFIG_HOME", f.Expand(c.xdg))
			path, wrapper := f.Expand(c.path), f.Root+"/engine/shizo.sh"
			args := strings.Fields("install " + c.target + " " + c.flag)

			f.run(0, c.done+" -> ", "", args...)
			if got := filesIn(t, f.Proj, os.Getenv("HOME")); !reflect.DeepEqual(got, []string{path}) {
				t.Errorf("wrote %q, want %s", got, path)
			}
			if fi, err := os.Lstat(path); err != nil || fi.Mode() != 0o644 {
				t.Errorf("%v, %v; want a regular 0644 file", fi, err)
			}
			if want, _ := rendered(t, c.target, wrapper); c.target != "claude-hook" && testenv.ReadFile(t, path) != want {
				t.Error("content differs from the render")
			}

			if strings.HasSuffix(c.target, "-skill") {
				if testenv.Exists(wrapper) {
					t.Error("skill install materialized a wrapper")
				}
			} else {
				f.checkWrapper(wrapper)
				if err := os.Remove(wrapper); err != nil {
					t.Fatal(err)
				}
				defer f.checkWrapper(wrapper)
			}
			f.run(0, "already installed -> ", "", args...)
		})
	}
}

func TestInstallOverExisting(t *testing.T) {
	for _, c := range []struct{ target, path string }{
		{"pi-extension", ".pi/extensions/shizo.ts"},
		{"opencode-plugin", ".opencode/plugins/shizo.js"},
		{"agents-skill", ".agents/skills/shizo/SKILL.md"},
	} {
		f := newInstall(t)
		path := filepath.Join(f.Proj, c.path)
		want, older := rendered(t, c.target, f.Root+"/engine/shizo.sh")
		moved, _ := rendered(t, c.target, "/old/engine/shizo.sh")
		done, linked := "installed ", ""
		if c.target == "agents-skill" {
			done, linked = "updated skill", "already exists and is not a regular file"
		}
		const differs = "already exists with different content"
		for _, s := range []struct{ name, content, link, err string }{
			{"older source", older, "", ""},
			{"moved binary", moved, "", ""},
			{"hand edited", want[:len(want)-1] + "x", "", differs},
			{"older and hand edited", strings.Replace(older, "older", "edited", 1), "", differs},
			{"foreign", "mine", "", differs},
			{"link", want, "upstream", linked},
			{"link to an older render", older, "upstream", linked},
			{"dangling link", "", "/nonexistent/shizo-pi.ts", linked},
		} {
			if s.name == "moved binary" && moved == want {
				continue
			}
			os.RemoveAll(filepath.Dir(path))
			file := path
			if s.link != "" {
				testenv.WriteFile(t, filepath.Dir(path), "x", "")
				os.Remove(filepath.Join(filepath.Dir(path), "x"))
				if s.link == "upstream" {
					file = filepath.Join(f.Root, "upstream")
					s.link = file
				}
				if err := os.Symlink(s.link, path); err != nil {
					t.Fatal(err)
				}
			}
			if s.content != "" {
				testenv.WriteFile(t, "", file, s.content)
			}
			before, _ := os.Lstat(path)

			if s.err != "" {
				f.run(1, "", s.err, "install", c.target)
				if after, err := os.Lstat(path); err != nil || after.Mode() != before.Mode() || s.content != "" && testenv.ReadFile(t, file) != s.content {
					t.Errorf("%s, %s: refused target was modified: %v", c.target, s.name, err)
				}
				continue
			}
			f.run(0, done, "", "install", c.target)
			if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || testenv.ReadFile(t, path) != want {
				t.Errorf("%s, %s: %v, %v; want the fresh render", c.target, s.name, fi, err)
			}
			if got := filesIn(t, filepath.Dir(path)); len(got) != 1 {
				t.Errorf("%s, %s: left over: %q", c.target, s.name, got)
			}
			if file != path && testenv.ReadFile(t, file) != s.content {
				t.Errorf("%s, %s: symlink upstream was modified", c.target, s.name)
			}
		}

		os.RemoveAll(path)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		f.run(1, "", "already exists", "install", c.target)
		if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
			t.Errorf("directory target modified: %v, %v", entries, err)
		}
	}
}

func TestInstallUsage(t *testing.T) {
	const targets = "expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill"
	f := newInstall(t)
	for args, want := range map[string]string{
		"":                             targets,
		"skill":                        targets,
		"claude-hook extra":            targets,
		"claude-skill agents-skill":    targets,
		"claude-hook --local --global": "--local and --global are mutually exclusive",
		"claude-hook --nope":           `unknown argument "--nope"`,
		"pi-extension --local":         "pi-extension has no --local scope",
		"opencode-plugin --local":      "opencode-plugin has no --local scope",
		"claude-skill --local":         "claude-skill has no --local scope",
		"agents-skill --local":         "agents-skill has no --local scope",
	} {
		f.run(2, "", want, strings.Fields("install "+args)...)
	}
	if got := filesIn(t, f.Root, f.Proj); got != nil {
		t.Errorf("usage errors wrote %q", got)
	}
	f.run(0, "", "", "install", "--help")
	for target := range installTargets() {
		if !strings.Contains(f.out, "shizo install "+target) {
			t.Errorf("help lacks %s", target)
		}
	}
}

func TestInstallHookSettings(t *testing.T) {
	const (
		ours  = `{"command":"$ROOT/engine/shizo.sh","type":"command"}`
		other = `{"command":"/other.sh","type":"command"}`
		fresh = `{"hooks":{"PreToolUse":[{"hooks":[` + ours + `],"matcher":"Bash"}]}}`
	)
	for _, c := range []struct{ name, settings, want, err string }{
		{"empty file", " \n", fresh, ""},
		{"null", "null", fresh, ""},
		{"null values", `{"hooks":{"PreToolUse":null}}`, fresh, ""},
		{"unrelated keys", `{"model":"opus","hooks":{"PostToolUse":[]}}`,
			`{"hooks":{"PostToolUse":[],"PreToolUse":[{"hooks":[` + ours + `],"matcher":"Bash"}]},"model":"opus"}`, ""},
		{"other Bash hook", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[` + other + `]}]}}`,
			`{"hooks":{"PreToolUse":[{"hooks":[` + other + `,` + ours + `],"matcher":"Bash"}]}}`, ""},
		{"stale wrapper path", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/old/root/shizo.sh"}]}]}}`, fresh, ""},
		{"other matcher", `{"hooks":{"PreToolUse":[{"matcher":"Write","hooks":[` + other + `]}]}}`,
			`{"hooks":{"PreToolUse":[{"hooks":[` + other + `],"matcher":"Write"},{"hooks":[` + ours + `],"matcher":"Bash"}]}}`, ""},
		{"non-object hooks", `{"hooks":"disabled"}`, "", `has a non-object "hooks" key — fix`},
		{"non-array PreToolUse", `{"hooks":{"PreToolUse":{"matcher":"Bash"}}}`, "", `has a non-array "PreToolUse" key — fix`},
		{"non-object matcher", `{"hooks":{"PreToolUse":["x"]}}`, "", "has a non-object entry in hooks.PreToolUse — fix"},
		{"non-array matcher hooks", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":"nope"}]}}`, "", `has a non-array "hooks" key — fix`},
		{"non-object hook", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":["x"]}]}}`, "", "has a non-object entry in the Bash matcher's hooks — fix"},
		{"malformed JSON", `{not json`, "", "is not valid JSON"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newInstall(t)
			path := testenv.WriteFile(t, f.Proj, ".claude/settings.json", c.settings)
			if c.err != "" {
				f.run(1, "", c.err, "install", "claude-hook")
				if testenv.ReadFile(t, path) != c.settings {
					t.Error("settings file was modified on failure")
				}
				return
			}
			f.run(0, "installed hook", "", "install", "claude-hook")
			var got bytes.Buffer
			if err := json.Compact(&got, []byte(testenv.ReadFile(t, path))); err != nil || got.String() != f.Expand(c.want) {
				t.Errorf("%v\n got %s\nwant %s", err, got.String(), f.Expand(c.want))
			}
		})
	}
}

func TestInstallWrapper(t *testing.T) {
	t.Run("umask", func(t *testing.T) {
		umask := syscall.Umask(0o077)
		t.Cleanup(func() { syscall.Umask(umask) })
		f := newInstall(t)
		f.run(0, "", "", "install", "claude-hook")
		f.checkWrapper(f.Root + "/engine/shizo.sh")
	})
	t.Run("not executable", func(t *testing.T) {
		f := newInstall(t)
		wrapper := testenv.WriteFile(t, f.Root, "engine/shizo.sh", string(embeddedWrapper))
		f.run(0, "", "", "install", "claude-hook")
		f.checkWrapper(wrapper)
	})
	for _, target := range []string{"claude-hook", "pi-extension", "opencode-plugin"} {
		t.Run("divergent, "+target, func(t *testing.T) {
			f := newInstall(t)
			wrapper := testenv.WriteFile(t, f.Root, "engine/shizo.sh", "#!/bin/sh\n# patched\n")
			f.run(1, "", "differs from the wrapper", "install", target)
			if testenv.ReadFile(t, wrapper) != "#!/bin/sh\n# patched\n" {
				t.Error("divergent wrapper was modified")
			}
			if got := filesIn(t, f.Proj); got != nil {
				t.Errorf("written despite divergent wrapper: %q", got)
			}
		})
	}
}

func TestMarkers(t *testing.T) {
	const body = "---\nname: x\n---\nhello\n"
	for format, is := range map[string]func([]byte) bool{extensionMarkerFmt: isExtensionRender, skillMarkerFmt: isSkillRender} {
		r := string(withMarker([]byte(body), format))
		marker := strings.TrimPrefix(r, body)
		if marker == r || !bytes.Equal(withMarker([]byte("a"), format), withMarker([]byte("a\n"), format)) {
			t.Fatalf("render = %q", r)
		}
		badMarker := []byte(r)
		if at := len(body) + strings.Index(marker, "=") + 1; badMarker[at] == '0' {
			badMarker[at] = '1'
		} else {
			badMarker[at] = '0'
		}
		for _, c := range []struct {
			name, b string
			want    bool
		}{
			{"render", r, true},
			{"embedded render", string(withMarker(shizo.Skill, format)), true},
			{"empty-body render", string(withMarker(nil, format)), true},
			{"empty", "", false},
			{"no marker", body, false},
			{"body edited", strings.Replace(r, "hello", "hellO", 1), false},
			{"marker edited", string(badMarker), false},
			{"marker without newline", r[:len(r)-1], false},
			{"text before", "x" + r, false},
			{"text after marker", r + "x\n", false},
			{"marker twice", r + marker, false},
		} {
			if got := is([]byte(c.b)); got != c.want {
				t.Errorf("%q, %s: recognized = %v, want %v", format, c.name, got, c.want)
			}
		}
	}
}

func TestRenderExtension(t *testing.T) {
	for _, src := range [][]byte{embeddedPiExtension, embeddedOpencodePlugin} {
		for _, p := range []string{"/home/u/.shizo/engine/shizo.sh", `/tmp/we"ird\path/shizo.sh`} {
			r, err := renderExtension(src, p)
			if err != nil {
				t.Fatal(err)
			}
			quoted, _ := json.Marshal(p)
			for _, want := range []string{"process.env.SHIZO_HOOK ?? " + string(quoted) + ";", `const SOURCE = "` + sourceHash(src) + `";`} {
				if !strings.Contains(string(r), want) {
					t.Errorf("render lacks %q", want)
				}
			}
			if !isExtensionRender(r) || isExtensionRender(src) || isExtensionRender(renderSkill(src)) {
				t.Error("render not told apart")
			}
		}
		if _, err := renderExtension(bytes.Replace(src, []byte(sourcePlaceholder), nil, 1), "/x"); err == nil {
			t.Error("missing source placeholder accepted")
		}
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

func TestExeDirBrewKeg(t *testing.T) {
	prefix := testenv.RealTempDir(t)
	keg := prefix + "/Cellar/shizo/0.6/bin"
	optLink, optBin := prefix+"/opt/shizo", prefix+"/opt/shizo/bin"
	for _, dir := range []string{keg, prefix + "/Cellar/shizo/0.7/bin"} {
		testenv.WriteExe(t, dir, "shizo")
	}
	testenv.WriteFile(t, prefix, "opt/x", "")
	testenv.Swap(t, &installExe, func() (string, error) { return keg + "/shizo", nil })

	link := func(to string) func() error { return func() error { return os.Symlink(to, optLink) } }
	for _, c := range []struct {
		name  string
		setup func() error
		want  string
	}{
		{"no opt link", func() error { return nil }, keg},
		{"opt -> other version", link("../Cellar/shizo/0.7"), keg},
		{"opt is a plain dir", func() error { return os.MkdirAll(optBin, 0o755) }, keg},
		{"opt -> this keg", link("../Cellar/shizo/0.6"), optBin},
	} {
		if err := os.RemoveAll(optLink); err != nil {
			t.Fatal(err)
		}
		if err := c.setup(); err != nil {
			t.Fatal(err)
		}
		if got, err := exeDir(); err != nil || got != c.want {
			t.Errorf("%s: exeDir() = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if got, err := ensureWrapper(); err != nil || got != optBin+"/shizo.sh" {
		t.Errorf("ensureWrapper() = %q, %v", got, err)
	}
}
