package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuiltinAssigns(t *testing.T) {
	cases := []struct {
		argv []string
		glob []int
		want bool
	}{
		{[]string{"printf", "-v", "X", "y"}, nil, true},
		{[]string{"printf", "-vX", "y"}, nil, true},
		{[]string{"printf", substToken, "X"}, nil, true},
		{[]string{"printf", "-[v]", "X"}, []int{1}, true},
		{[]string{"printf", "%s", "*"}, []int{2}, false},
		{[]string{"printf", "--", "-v"}, nil, false},
		{[]string{"printf", "%s", "-v"}, nil, false},
		{[]string{"printf"}, nil, false},
		{[]string{"printf", "%n", "X"}, nil, true},
		{[]string{"printf", "a%-5lnb", "X"}, nil, true},
		{[]string{"printf", "%*.*n", "1", "2", "X"}, nil, true},
		{[]string{"printf", "%-%n", "X"}, nil, true},
		{[]string{"printf", "--", "%n", "X"}, nil, true},
		{[]string{"printf", "--", substToken, "X"}, nil, true},
		{[]string{"printf", "--", "-[v]", "X"}, []int{2}, true},
		{[]string{"printf", "%%n"}, nil, false},
		{[]string{"printf", "%s\\n", "x"}, nil, false},
		{[]string{"printf", "--"}, nil, false},
		{[]string{"test", "-v", "X"}, nil, true},
		{[]string{"[", "-R", "X", "]"}, nil, true},
		{[]string{"[", "-f", substToken, "]"}, nil, true},
		{[]string{"[", "-f", "*.go", "]"}, []int{2}, true},
		{[]string{"test", "-f", "go.mod"}, nil, false},
		{[]string{"echo", "-v"}, nil, false},
		{[]string{"echo", "-?"}, []int{1}, false},
	}
	for _, tc := range cases {
		globbed := make([]bool, len(tc.argv))
		for _, i := range tc.glob {
			globbed[i] = true
		}
		if got := builtinAssigns(tc.argv, globbed); got != tc.want {
			t.Errorf("%v: got %v want %v", displayArgv(tc.argv), got, tc.want)
		}
	}
}

func mkExe(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSafeBuiltin(t *testing.T) {
	for _, b := range []string{"cd", "echo", "printf", "test", "["} {
		if res := resolveCommand(b, nil, "/", "", nil); !res.builtin {
			t.Errorf("%q should be a safe builtin", b)
		}
	}
}

func TestResolveTrusted(t *testing.T) {
	trusted := t.TempDir()
	mkExe(t, trusted, "git")
	res := resolveCommand("git", []string{trusted}, "/", trusted, nil)
	if res.err != "" || res.path != filepath.Join(trusted, "git") {
		t.Errorf("expected resolve in trusted dir, got %+v", res)
	}
}

func TestResolveUntrusted(t *testing.T) {
	dir := t.TempDir()
	mkExe(t, dir, "git")
	res := resolveCommand("git", []string{"/some/other/dir"}, "/", dir, nil)
	if res.err == "" {
		t.Error("binary in untrusted dir should be denied")
	}
}

func TestResolveShadow(t *testing.T) {
	shadow := t.TempDir()
	real := t.TempDir()
	mkExe(t, shadow, "git")
	mkExe(t, real, "git")
	path := shadow + string(os.PathListSeparator) + real
	res := resolveCommand("git", []string{real}, "/", path, nil)
	if res.err == "" {
		t.Errorf("shadowed git should deny, got %+v", res)
	}
}

func TestResolveNotFound(t *testing.T) {
	res := resolveCommand("definitely-not-a-real-binary-xyz", nil, "/", t.TempDir(), nil)
	if res.err == "" {
		t.Error("missing binary should deny")
	}
}

// Bash follows a symlink before `..` and expands `~`, so both would run a
// different file than the cleaned path (docs/EVALUATION.md step 10).
func TestResolveUnresolvablePath(t *testing.T) {
	cwd := t.TempDir()
	bin := filepath.Join(cwd, "bin")
	mkExe(t, bin, "tool")
	mkExe(t, filepath.Join(cwd, "~", "bin"), "tool")
	trusted := []string{bin, filepath.Join(cwd, "~", "bin")}
	for _, tc := range []struct {
		name string
		want string
	}{
		{"./link/../bin/tool", "'..'"},
		{"bin/../bin/tool", "'..'"},
		{"../" + filepath.Base(cwd) + "/bin/tool", "'..'"},
		{cwd + "/link/../bin/tool", "'..'"},
		{"~/../bin/tool", "'~'"},
		{"~/bin/tool", "'~'"},
		{"~user/bin/tool", "'~'"},
		{"~+/bin/tool", "'~'"},
		{"~-/bin/tool", "'~'"},
		{"./bin/tool", ""},
		{"bin//./tool", ""},
		{bin + "/tool", ""},
		{"./~/bin/tool", ""},
	} {
		res := resolveCommand(tc.name, trusted, cwd, "", nil)
		if tc.want == "" && res.err != "" || tc.want != "" && !strings.Contains(res.err, tc.want) {
			t.Errorf("%q: got %+v, want reason containing %q", tc.name, res, tc.want)
		}
	}
}

func TestResolveUnresolvablePathEntry(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	untrusted := filepath.Join(root, "untrusted")
	missing := filepath.Join(root, "missing")
	hookDir := filepath.Join(root, "hook")
	mkExe(t, bin, "git")
	mkExe(t, untrusted, "git")
	trusted := []string{bin, hookDir}
	for _, dir := range []string{"", "node_modules/.bin", "~/bin", "~"} {
		mkExe(t, filepath.Join(hookDir, dir), "git")
		trusted = append(trusted, filepath.Join(hookDir, dir))
	}

	relative := func(pos, entry, name string) string {
		return "PATH entry " + pos + " (\"" + entry + "\") is not an absolute directory, so bash may run a different file than the one checked: " +
			name + "; use only absolute directories in the PATH the harness starts with"
	}
	dotDot := func(pos, entry, name string) string {
		return "PATH entry " + pos + " (\"" + entry + "\") contains '..', so bash may run a different file than the one checked: " +
			name + "; use only absolute directories without '..' in the PATH the harness starts with"
	}
	link := root + "/link/../bin"
	outside := "command resolves outside trusted directories: " + untrusted + "/git"

	cases := []struct {
		name, path string
		wantErr    string
	}{
		{"git", ":" + bin, relative("1", "", "git")},
		{"git", missing + "::" + bin, relative("2", "", "git")},
		{"git", ".:" + bin, relative("1", ".", "git")},
		{"git", "node_modules/.bin:" + bin, relative("1", "node_modules/.bin", "git")},
		{"git", "../bin:" + bin, relative("1", "../bin", "git")},
		{"git", "~:" + bin, relative("1", "~", "git")},
		{"git", "~/bin:" + bin, relative("1", "~/bin", "git")},
		{"git", link + ":" + bin, dotDot("1", link, "git")},
		{"git", missing + ":" + link, dotDot("2", link, "git")},
		{"git", bin + "/..:" + bin, dotDot("1", bin+"/..", "git")},

		{"git", bin + ":", ""},
		{"git", bin + "::" + untrusted, ""},
		{"git", bin + ":.:node_modules/.bin:~/bin:" + link, ""},
		{"git", missing + ":" + bin + "/:", ""},
		{"git", untrusted + "::" + bin, outside},

		{"gti", bin + ":", relative("2", "", "gti")},
		{"gti", "", relative("1", "", "gti")},
		{"gti", bin, "command not found in PATH: gti"},

		{bin + "/git", ":" + link, ""},
		{"bin/git", ":" + link, ""},
	}
	for _, dir := range []string{hookDir, t.TempDir()} {
		t.Chdir(dir)
		for _, tc := range cases {
			res := resolveCommand(tc.name, trusted, root, tc.path, nil)
			if res.err != tc.wantErr || tc.wantErr == "" && res.path != filepath.Join(bin, "git") {
				t.Errorf("%s with PATH=%q in %s: got %+v, want reason %q", tc.name, tc.path, dir, res, tc.wantErr)
			}
		}
		if res := resolveCommand("cd", nil, root, ":"+link, nil); !res.builtin {
			t.Errorf("cd in %s: got %+v, want a safe builtin", dir, res)
		}
	}
}

func TestResolveSlashRelative(t *testing.T) {
	cwd := t.TempDir()
	mkExe(t, cwd, "script.sh")
	res := resolveCommand("./script.sh", nil, cwd, "", nil)
	if res.err == "" {
		t.Error("./script.sh in untrusted cwd should deny")
	}
	res = resolveCommand("./script.sh", []string{cwd}, cwd, "", nil)
	if res.err != "" {
		t.Errorf("./script.sh in trusted cwd should resolve, got %+v", res)
	}
}

func TestResolveChangeablePathEntry(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	other := filepath.Join(root, "other")
	mkExe(t, bin, "git")
	mkExe(t, other, "curl")
	ws, ro := filepath.Join(root, "ws"), filepath.Join(root, "ro")
	trusted := []string{bin, filepath.Join(root, "trusted")}

	changed := func(pos, name string) string {
		return "PATH entry " + pos + " (\"" + ws + "\") can be changed inside the sandbox (\"" + root + "\" is writable), " +
			"so a planted program could run instead of the one checked: " + name + "; move the entry behind the trusted directories " +
			"in the PATH the harness starts with, or make it read-only in the sandbox profile"
	}
	for _, tc := range []struct {
		name, path string
		probed     []string
		wantErr    string
	}{
		{"git", ws + ":" + bin, []string{ws}, changed("1", "git")},
		{"git", ro + ":" + ws + ":" + bin, []string{ro, ws}, changed("2", "git")},
		{"git", ro + ":" + bin, []string{ro}, ""},
		{"git", bin + ":" + ws, nil, ""},
		{"git", trusted[1] + "/:" + bin, nil, ""},
		{"curl", ws + ":" + other, nil, "command resolves outside trusted directories: " + other + "/curl"},
		{"gti", ws + ":" + bin, nil, "command not found in PATH: gti"},
		{"cd", ws + ":" + bin, nil, ""},
		{bin + "/git", ws + ":" + bin, nil, ""},
		{"bin/git", ws + ":" + bin, nil, ""},
	} {
		var probed []string
		probe := func(entry string) string {
			probed = append(probed, entry)
			if entry == ws {
				return `"` + root + `" is writable`
			}
			return ""
		}
		res := resolveCommand(tc.name, trusted, root, tc.path, probe)
		if res.err != tc.wantErr {
			t.Errorf("%s with PATH=%q: got %+v, want reason %q", tc.name, tc.path, res, tc.wantErr)
		}
		if !slices.Equal(probed, tc.probed) {
			t.Errorf("%s with PATH=%q: probed %q, want %q", tc.name, tc.path, probed, tc.probed)
		}
	}
}
