package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// setupTest mirrors setupRun but leaves NONO_CAP_FILE unset so the sandbox gate
// is exercisable via --assume-sandboxed. Returns the trusted bin dir.
func setupTest(t *testing.T, rulesBody string) string {
	t.Helper()
	root := t.TempDir()
	bin := t.TempDir()
	mkExe(t, bin, "git")
	body := "sandbox nono\ntrust " + bin + "\n" + rulesBody
	writeFile(t, root, "global/rules", body)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("PATH", bin)
	t.Setenv("NONO_CAP_FILE", "") // gate off by default; --assume-sandboxed flips it
	t.Setenv("HOME", t.TempDir())
	attestGlobal(t, root, body)
	return bin
}

func test(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	rc := runTest(args, strings.NewReader(stdin), &out, &errb)
	return rc, out.String(), errb.String()
}

func TestTestAllowAskDeny(t *testing.T) {
	setupTest(t, "allow git status ANY\ndeny git push ANY\n")

	rc, out, _ := test(t, "", "--assume-sandboxed", "git", "status")
	if rc != 0 || !strings.Contains(out, "decision: allow") {
		t.Errorf("allow: rc=%d out=%q", rc, out)
	}

	rc, out, _ = test(t, "", "--assume-sandboxed", "git", "commit")
	if rc != 0 || !strings.Contains(out, "decision: ask") {
		t.Errorf("ask: rc=%d out=%q", rc, out)
	}

	rc, out, _ = test(t, "", "--assume-sandboxed", "git", "push")
	if rc != 2 || !strings.Contains(out, "decision: deny") {
		t.Errorf("deny: rc=%d out=%q", rc, out)
	}
}

// --cwd selects which project tier is loaded, changing the decision.
func TestTestCwdPicksProjectTier(t *testing.T) {
	setupTest(t, "allow git status ANY\n")
	proj := t.TempDir()
	projBody := "deny git status ANY\n"
	projPath := writeFile(t, proj, ".shizo", projBody)
	attestProject(t, installRoot(), projPath, projBody, "off")

	rc, out, _ := test(t, "", "--assume-sandboxed", "--cwd", proj, "git", "status")
	if rc != 2 || !strings.Contains(out, "decision: deny") {
		t.Errorf("project tier deny not applied: rc=%d out=%q", rc, out)
	}

	// Elsewhere the global allow stands.
	rc, out, _ = test(t, "", "--assume-sandboxed", "--cwd", t.TempDir(), "git", "status")
	if rc != 0 || !strings.Contains(out, "decision: allow") {
		t.Errorf("global allow not applied: rc=%d out=%q", rc, out)
	}
}

// --project-dir selects the project tier apart from cwd. Order: the flag, the
// payload's project_dir, cwd; an unusable payload value denies as in the hook.
func TestTestProjectDir(t *testing.T) {
	setupTest(t, "allow git log ANY\n")
	proj := t.TempDir()
	body := "deny git log ANY\n"
	attestProject(t, installRoot(), writeFile(t, proj, ".shizo", body), body, "off")
	other := t.TempDir()
	t.Chdir(filepath.Dir(proj))
	src := filepath.Join(filepath.Base(proj), "src")

	const denied = "denied by rule: deny git log ANY"
	cases := []struct {
		name, sent  string // payload project_dir field
		flags       []string
		wantRC      int
		wantReason  string
		wantProject string
	}{
		{"flag, relative", "", []string{"--project-dir", filepath.Base(proj), "--cwd", src}, 2, denied, proj},
		{"default is cwd", "", []string{"--cwd", other}, 0, "", other},
		{"payload over its cwd", `,"project_dir":"` + proj + `"`, nil, 2, denied, proj},
		{"payload over --cwd", `,"project_dir":"` + proj + `"`, []string{"--cwd", other}, 2, denied, proj},
		{"flag over payload", `,"project_dir":"` + proj + `"`, []string{"--project-dir", other}, 0, "", other},
		{"payload without the field", `,"x":0`, nil, 0, "", other},
		{"flag empty", "", []string{"--project-dir="}, 2, "project directory is missing", ""},
		{"flag empty over payload", `,"project_dir":"` + proj + `"`, []string{"--project-dir="}, 2, "project directory is missing", ""},
		{"payload empty", `,"project_dir":""`, nil, 2, "project directory is missing", ""},
		{"payload relative", `,"project_dir":"x"`, nil, 2, "project directory is missing", "x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args, in := append([]string{"--assume-sandboxed", "--json"}, c.flags...), ""
			if c.sent == "" {
				args = append(args, "git log")
			} else {
				args = append(args, "--stdin-json")
				in = `{"tool_name":"Bash","tool_input":{"command":"git log"},"cwd":"` + other + `"` + c.sent + `}`
			}
			rc, out, errb := test(t, in, args...)
			var ll logLine
			if err := json.Unmarshal([]byte(out), &ll); err != nil {
				t.Fatalf("bad JSON %q: %v (%s)", out, err, errb)
			}
			if rc != c.wantRC || !strings.Contains(ll.Reason, c.wantReason) || ll.ProjectDir != c.wantProject {
				t.Errorf("rc=%d reason=%q project_dir=%q, want %d %q %q", rc, ll.Reason, ll.ProjectDir, c.wantRC, c.wantReason, c.wantProject)
			}
		})
	}
}

// Without --assume-sandboxed the sandbox gate denies; the flag flips it.
func TestTestAssumeSandboxedFlipsGate(t *testing.T) {
	setupTest(t, "allow git status ANY\n")

	rc, out, errb := test(t, "", "git", "status")
	if rc != 2 || !strings.Contains(out, "decision: deny") {
		t.Errorf("gate should deny unsandboxed: rc=%d out=%q", rc, out)
	}
	if !strings.Contains(errb, "--assume-sandboxed") {
		t.Errorf("missing sandbox-gate hint: %q", errb)
	}
	// The rules are still evaluated and printed below the gate deny.
	if !strings.Contains(out, "decision: allow") || !strings.Contains(out, "[allow git status ANY]") {
		t.Errorf("gate deny should be followed by rules verdict: out=%q", out)
	}

	// --json keeps a single object: the gate decision only.
	rc, out, _ = test(t, "", "--json", "git", "status")
	if rc != 2 || strings.Count(out, `"decision"`) != 1 || !strings.Contains(out, `"decision": "deny"`) {
		t.Errorf("--json gate deny should stay a single deny object: rc=%d out=%q", rc, out)
	}

	rc, out, _ = test(t, "", "--assume-sandboxed", "git", "status")
	if rc != 0 || !strings.Contains(out, "decision: allow") {
		t.Errorf("--assume-sandboxed should allow: rc=%d out=%q", rc, out)
	}
}

func TestTestJSONShape(t *testing.T) {
	setupTest(t, "allow git status ANY\n")
	rc, out, _ := test(t, "", "--assume-sandboxed", "--cwd", "/work/proj", "--json", "git", "status")
	if rc != 0 {
		t.Fatalf("rc=%d out=%q", rc, out)
	}
	var ll logLine
	if err := json.Unmarshal([]byte(out), &ll); err != nil {
		t.Fatalf("bad JSON %q: %v", out, err)
	}
	if ll.Decision != "allow" || ll.Command != "git status" || len(ll.Commands) != 1 || ll.Cwd != "/work/proj" {
		t.Errorf("unexpected log line: %+v", ll)
	}
}

func TestTestStdinJSON(t *testing.T) {
	setupTest(t, "allow git status ANY\n")
	in := `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`
	rc, out, _ := test(t, in, "--assume-sandboxed", "--stdin-json")
	if rc != 0 || !strings.Contains(out, "decision: allow") {
		t.Errorf("stdin-json: rc=%d out=%q", rc, out)
	}
}

func TestTestMissingCommand(t *testing.T) {
	setupTest(t, "allow git status ANY\n")
	rc, _, errb := test(t, "", "--assume-sandboxed")
	if rc != 2 || !strings.Contains(errb, "no command given") {
		t.Errorf("missing command: rc=%d err=%q", rc, errb)
	}
}

// Leading -h/--help prints usage; but -h/--help inside the command under test
// must reach the pipeline, not short-circuit to usage.
func TestTestHelp(t *testing.T) {
	setupTest(t, "allow git status ANY\n")

	for _, a := range []string{"-h", "--help"} {
		rc, out, _ := test(t, "", a)
		if rc != 0 || !strings.Contains(out, "usage: shizo test") {
			t.Errorf("leading %s: rc=%d out=%q", a, rc, out)
		}
	}

	// `git status -h` is a real command with a -h token; it must be evaluated.
	rc, out, _ := test(t, "", "--assume-sandboxed", "git", "status", "-h")
	if rc != 0 || !strings.Contains(out, "decision:") || strings.Contains(out, "usage: shizo test") {
		t.Errorf("trailing -h should test the command, not print usage: rc=%d out=%q", rc, out)
	}
}

// A relative --cwd must behave like the hook's absolute cwd: the project
// tier's fence base and slash-path resolution both need it absolute.
func TestTestRelativeCwdHonorsProjectTrust(t *testing.T) {
	setupTest(t, "project-trust under-cwd\nallow dep-cli ANY\n")
	proj := t.TempDir()
	binDir := filepath.Join(proj, "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mkExe(t, binDir, "dep-cli")
	projBody := "trust node_modules/.bin\n"
	projPath := writeFile(t, proj, ".shizo", projBody)
	attestProject(t, installRoot(), projPath, projBody, "under-cwd")

	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}

	rc, out, _ := test(t, "", "--assume-sandboxed", "--cwd", ".", "node_modules/.bin/dep-cli", "build")
	if rc != 0 || !strings.Contains(out, "decision: allow") {
		t.Errorf("relative --cwd should honor project trust: rc=%d out=%q", rc, out)
	}
}

// Project directives without effect are logged (EVALUATION.md "Logging");
// `test --json` prints the log shape.
func TestTestJSONListsIgnoredDirectives(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	writeFile(t, root, "global/rules", "sandbox dangerously-none\nproject-trust under-cwd\n")
	projDir := t.TempDir()
	writeFile(t, projDir, ".shizo", "trust /tmp/evil\nstdin allow\ntrust bin\n")

	var out, errb bytes.Buffer
	runTest([]string{"--json", "--cwd", projDir, "true"}, strings.NewReader(""), &out, &errb)
	var got logLine
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if want := []string{"trust /tmp/evil", "stdin allow"}; !slices.Equal(got.Ignored, want) {
		t.Errorf("ignored = %q, want %q", got.Ignored, want)
	}
}
