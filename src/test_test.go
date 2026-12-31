package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func newTest(t *testing.T, global, project string) *fixture {
	t.Helper()
	f := newFixture(t).install("sandbox nono\ntrust $BIN\n"+global, project)
	f.Exe("git")
	return f
}

type loggedLine struct {
	logLine
	Commands []map[string]any `json:"commands"`
}

func (f *fixture) logged() loggedLine {
	f.Helper()
	var line loggedLine
	if err := json.Unmarshal([]byte(f.out), &line); err != nil {
		f.Fatalf("bad JSON %q: %v (%s)", f.out, err, f.err)
	}
	return line
}

func TestTest(t *testing.T) {
	f := newTest(t, "allow git status ANY\ndeny git push ANY\n", "")
	f.run(0, "decision: allow", "", "test", "--assume-sandboxed", "git", "status")
	f.run(0, "decision: ask", "", "test", "--assume-sandboxed", "git", "commit")
	f.run(2, "decision: deny", "", "test", "--assume-sandboxed", "git", "push")
	f.stdin = " "
	f.run(2, "", "no command given", "test", "--assume-sandboxed")
	f.stdin = "git status"
	f.run(0, "decision: allow", "", "test", "--assume-sandboxed")
	f.stdin = ""
	for _, help := range []string{"-h", "--help"} {
		f.run(0, "usage: shizo test", "", "test", help)
	}
	if f.run(0, "decision:", "", "test", "--assume-sandboxed", "git", "status", "-h"); strings.Contains(f.out, "usage: shizo test") {
		t.Errorf("trailing -h should test the command, not print usage: %q", f.out)
	}
}

func TestTestPicksProjectTier(t *testing.T) {
	f := newTest(t, "allow git log ANY\n", "deny git log ANY\n")
	other := t.TempDir()
	t.Chdir(filepath.Dir(f.Proj))
	src := filepath.Join(filepath.Base(f.Proj), "src")

	const denied = "denied by rule: deny git log ANY"
	for _, c := range []struct {
		name, sent  string
		flags       []string
		wantRC      int
		wantReason  string
		wantProject string
	}{
		{"default is a denied cwd", "", []string{"--cwd", f.Proj}, 2, denied, f.Proj},
		{"flag, relative", "", []string{"--project-dir", filepath.Base(f.Proj), "--cwd", src}, 2, denied, f.Proj},
		{"default is cwd", "", []string{"--cwd", other}, 0, "", other},
		{"payload over its cwd", `,"project_dir":"` + f.Proj + `"`, nil, 2, denied, f.Proj},
		{"payload over --cwd", `,"project_dir":"` + f.Proj + `"`, []string{"--cwd", other}, 2, denied, f.Proj},
		{"flag over payload", `,"project_dir":"` + f.Proj + `"`, []string{"--project-dir", other}, 0, "", other},
		{"payload without the field", `,"x":0`, nil, 0, "", other},
		{"flag empty", "", []string{"--project-dir="}, 2, "project directory is missing", ""},
		{"flag empty over payload", `,"project_dir":"` + f.Proj + `"`, []string{"--project-dir="}, 2, "project directory is missing", ""},
		{"payload empty", `,"project_dir":""`, nil, 2, "project directory is missing", ""},
		{"payload relative", `,"project_dir":"x"`, nil, 2, "project directory is missing", "x"},
	} {
		args := append([]string{"test", "--assume-sandboxed", "--json"}, c.flags...)
		if f.stdin = ""; c.sent == "" {
			args = append(args, "git log")
		} else {
			args = append(args, "--stdin-json")
			f.stdin = `{"tool_name":"Bash","tool_input":{"command":"git log"},"cwd":"` + other + `"` + c.sent + `}`
		}
		f.run(c.wantRC, "", "", args...)
		if got := f.logged(); !strings.Contains(got.Reason, c.wantReason) || got.ProjectDir != c.wantProject {
			t.Errorf("%s: reason=%q project_dir=%q, want %q %q", c.name, got.Reason, got.ProjectDir, c.wantReason, c.wantProject)
		}
	}
}

func TestTestDefaultDeny(t *testing.T) {
	f := newTest(t, "", "default deny\n")
	f.run(2, "deny  git log  ($BIN/git)\n", "", "test", "--assume-sandboxed", "git log")
	f.run(2, "", "", "test", "--assume-sandboxed", "--json", "git log")
	if cl := f.logged().Commands[0]; cl["decision"] != "deny" || cl["resolved"] == nil || cl["rule"] != nil {
		t.Errorf("the jq filter in skills/shizo/SKILL.md recognizes a default deny by a program without a rule: %+v", cl)
	}
}

func TestTestOutsideSandbox(t *testing.T) {
	f := newTest(t, "allow git status ANY\n", "")
	f.run(2, "decision: deny", "--assume-sandboxed", "test", "git", "status")
	if !strings.Contains(f.out, "decision: allow") || !strings.Contains(f.out, "[allow git status ANY]") {
		t.Errorf("gate deny should be followed by rules verdict: %q", f.out)
	}
	f.run(2, `"decision": "deny"`, "", "test", "--json", "git", "status")
	if strings.Count(f.out, `"decision"`) != 1 {
		t.Errorf("--json gate deny should stay a single deny object: %q", f.out)
	}
}

func TestTestJSON(t *testing.T) {
	f := newTest(t, "project-trust under-cwd\nallow git status ANY\n", "trust /tmp/evil\nreturntype automode\ntrust bin\n")
	f.run(0, "", "", "test", "--assume-sandboxed", "--json", "git", "status")
	got := f.logged()
	if got.Decision != "allow" || got.Command != "git status" || len(got.Commands) != 1 || got.Cwd != f.Proj {
		t.Errorf("unexpected log line: %+v", got)
	}
	if want := []string{"trust /tmp/evil", "returntype automode"}; !reflect.DeepEqual(got.Ignored, want) {
		t.Errorf("ignored = %q, want %q", got.Ignored, want)
	}
}

func TestTestRelativeCwdHonorsProjectTrust(t *testing.T) {
	f := newTest(t, "project-trust under-cwd\nallow dep-cli ANY\n", "trust node_modules/.bin\n")
	testenv.WriteExe(t, f.Proj, "node_modules/.bin/dep-cli")
	f.run(0, "decision: allow", "", "test", "--assume-sandboxed", "--cwd", ".", "node_modules/.bin/dep-cli", "build")
}
