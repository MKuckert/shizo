package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"shizo/src/testenv"
)

var unmarked = []string{
	"**/*_test.go",
	"**/*.md",
	"LICENSE",
	"**/.gitignore",
	"skills-lock.json",
	"docs.go",
	"docs/",
	"plans/",
	"site/",
	"skills/",
	".agents/",
	".claude/skills/",
	".opencode/skills",
	"cmd/ssg/main.go",
	"conf/editor/",
	"tools/agentloop/links.go",
	"tools/mutants/",
	"src/cli.go",
	"src/color.go",
	"src/docs.go",
	"src/info.go",
	"src/install.go",
	"src/install_skill.go",
	"src/terminal_*.go",
	"src/test.go",
	"src/validate.go",
}

// mapGlob compiles a path the way focus does (its src/glob.ts), without braces.
func mapGlob(glob string) *regexp.Regexp {
	g := strings.TrimPrefix(glob, "/")
	if strings.HasSuffix(g, "/") {
		g += "**"
	}
	re := strings.NewReplacer(`\*\*/`, "(?:[^/]+/)*", `\*\*`, ".*", `\*`, "[^/]*", `\?`, "[^/]").Replace(regexp.QuoteMeta(g))
	return regexp.MustCompile("^" + re + "$")
}

func TestMapGlob(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"go.mod", "cmd/ssg/go.mod", false},
		{"**/go.mod", "cmd/ssg/go.mod", true},
		{"**/go.mod", "go.mod", true},
		{".shizo", ".shizo", true},
		{"/src/main.go", "src/main.go", true},
		{"src/main.go", "tools/src/main.go", false},
		{"src/main.go", "src/mainxgo", false},
		{"src", "src/main.go", false},
		{".github/workflows/", ".github/workflows/ci.yml", true},
		{"docs/", "docs/tooling/CI.md", true},
		{"src/*_test.go", "src/a/b_test.go", false},
		{"src/**/x.go", "src/a/b/x.go", true},
	} {
		if got := mapGlob(c.glob).MatchString(c.path); got != c.want {
			t.Errorf("mapGlob(%q) on %q = %v, want %v", c.glob, c.path, got, c.want)
		}
	}
}

func TestFocusMapCoversEveryFile(t *testing.T) {
	out, err := exec.Command("git", "-C", "..", "ls-files", "-z").Output()
	testenv.Needs(t, err == nil, "not a git checkout")
	files := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")

	data, err := os.ReadFile("../.focus.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Areas []struct {
			Name, Check, Level string
			Code               []string
		}
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}

	matches := func(where, glob string) []string {
		re := mapGlob(glob)
		var hit []string
		for _, f := range files {
			if re.MatchString(f) {
				hit = append(hit, f)
			}
		}
		if len(hit) == 0 {
			t.Errorf("%s: %q matches no file", where, glob)
		}
		return hit
	}

	marked, critical, left := map[string]bool{".focus.json": true}, map[string]bool{}, map[string]bool{}
	for _, a := range m.Areas {
		if a.Check == "" || !slices.Contains([]string{"critical", "high", "medium"}, a.Level) {
			t.Errorf("area %q: needs a check and a level of critical, high or medium", a.Name)
		}
		for _, entry := range a.Code {
			if strings.ContainsAny(entry, "!#{") {
				t.Errorf("area %q: %q: mark whole files, this test can't tell what an exclusion, a symbol or a brace leaves out", a.Name, entry)
				continue
			}
			for _, f := range matches(a.Name, entry) {
				marked[f] = true
				if a.Level == "critical" {
					critical[f] = true
				}
			}
		}
	}
	for _, glob := range unmarked {
		for _, f := range matches("unmarked", glob) {
			left[f] = true
		}
	}

	for _, f := range files {
		switch {
		case !marked[f] && !left[f]:
			t.Errorf("%s: add it to an area in .focus.json, or to unmarked if it cannot loosen the gate", f)
		case marked[f] && slices.Contains(unmarked, f):
			t.Errorf("%s: both in .focus.json and unmarked", f)
		}
		if strings.HasPrefix(f, "src/gate/") && !strings.HasSuffix(f, "_test.go") && !critical[f] {
			t.Errorf("%s: every file of the gate package must be critical in .focus.json", f)
		}
	}
}
