package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// unmarked lists the files .reviewmap.json leaves out on purpose: nothing in
// them can loosen the gate. They are not `low` entries in the map, because
// Review Map calls every file it lists sensitive (docs/tooling/CI.md). The map
// wins where a folder or wildcard here also covers a file it lists.
var unmarked = []string{
	"*_test.go",
	"*.md",
	"LICENSE",
	".gitignore",
	"/skills-lock.json",
	"/docs.go",
	"/docs/",
	"/plans/",
	"/site/",
	"/skills/",
	"/.agents/",
	"/.claude/skills/",
	"/.opencode/skills",
	"/cmd/ssg/main.go",
	"/conf/editor/",
	"/tools/pathaudit.sh",
	"/tools/agentloop/links.go",
	"/src/cli.go",
	"/src/color.go",
	"/src/docs.go",
	"/src/info.go",
	"/src/install.go",
	"/src/install_skill.go",
	"/src/terminal_*.go",
	"/src/test.go",
	"/src/validate.go",
}

// mapGlob compiles a path pattern the way Review Map 1.16.0 does (globToRegExp
// in its src/core/config.ts): without an inner slash it matches in any folder.
func mapGlob(glob string) *regexp.Regexp {
	folder := "(?:.*/)?"
	if strings.Contains(strings.TrimSuffix(glob, "/"), "/") {
		folder = ""
	}
	g := strings.TrimPrefix(glob, "/")
	if strings.HasSuffix(g, "/") {
		g += "**"
	}
	re := regexp.QuoteMeta(g)
	for _, r := range [][2]string{{`\*\*/`, "(?:.*/)?"}, {`\*\*`, ".*"}, {`\*`, "[^/]*"}, {`\?`, "[^/]"}} {
		// The replacements hold "*" and "?" themselves, but never escaped.
		re = strings.ReplaceAll(re, r[0], r[1])
	}
	return regexp.MustCompile("^" + folder + re + "(?:/.*)?$")
}

func TestMapGlob(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"go.mod", "cmd/ssg/go.mod", true},
		{"/.shizo", ".shizo", true},
		{"/.shizo", "src/.shizo", false},
		{"src/main.go", "tools/src/main.go", false},
		{"src/main.go", "src/mainxgo", false},
		{".github/workflows/", ".github/workflows/ci.yml", true},
		{"/docs/", "docs/tooling/CI.md", true},
		{"src/*_test.go", "src/a/b_test.go", false},
		{"/src/**/x.go", "src/a/b/x.go", true},
	} {
		if got := mapGlob(c.glob).MatchString(c.path); got != c.want {
			t.Errorf("mapGlob(%q) on %q = %v, want %v", c.glob, c.path, got, c.want)
		}
	}
}

// Every tracked file is either in the map or left out on purpose, and no
// pattern is dead, so a new or renamed file cannot go unnoticed.
func TestReviewMapCoversEveryFile(t *testing.T) {
	out, err := exec.Command("git", "-C", "..", "ls-files", "-z").Output()
	needs(t, err == nil, "not a git checkout")
	files := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")

	data, err := os.ReadFile("../.reviewmap.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Watch map[string]string
		Team  struct{ Checklists []struct{ Paths []string } }
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}

	// matches returns the files a pattern covers and reports a dead one.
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

	watched, careful, listed, left := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for glob, level := range m.Watch {
		for _, f := range matches("watch", glob) {
			watched[f] = true
			if level == "high" || level == "critical" {
				careful[f] = true
			}
		}
	}
	for _, c := range m.Team.Checklists {
		for _, glob := range c.Paths {
			for _, f := range matches("checklists", glob) {
				listed[f] = true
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
		case !watched[f] && !left[f]:
			t.Errorf("%s: give it a level in .reviewmap.json, or add it to unmarked if it cannot loosen the gate", f)
		case watched[f] && slices.Contains(unmarked, "/"+f):
			t.Errorf("%s: both in .reviewmap.json and unmarked", f)
		}
		if careful[f] && !listed[f] {
			t.Errorf("%s: needs a careful look, but no checklist says what to check", f)
		}
	}
}
