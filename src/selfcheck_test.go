package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func skipIfRoot(t *testing.T) {
	t.Helper()
	needs(t, os.Geteuid() != 0, "permission probes are meaningless as root")
}

func newSelfcheck(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	t.Setenv("HOME", f.root)
	f.write(true, "sandbox nono\nallow git status ANY\n")
	for _, dir := range []string{"engine", "attestations", ".shizo/logs"} {
		if err := os.MkdirAll(filepath.Join(f.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.engine("engine")
	return f
}

// checkResults compares name -> "kind pass|fail part of the detail"; checks not in want must pass.
func checkResults(t *testing.T, results []checkResult, count int, want map[string]string) {
	t.Helper()
	if len(results) != count {
		t.Errorf("got %d results, want %d", len(results), count)
	}
	for _, r := range results {
		w, ok := want[r.Name]
		if !ok {
			w = string(r.Kind) + " pass"
		}
		delete(want, r.Name)
		kind, rest, _ := strings.Cut(w, " ")
		verdict, detail, _ := strings.Cut(rest, " ")
		if string(r.Kind) != kind || r.Pass != (verdict == "pass") || !strings.Contains(r.Detail, detail) {
			t.Errorf("%+v, want %s", r, w)
		}
	}
	for name := range want {
		t.Errorf("no check %q", name)
	}
}

const (
	gitConfig = ".git/config not writable"
	gitHooks  = ".git/hooks/ not writable"
	settings  = ".claude/settings.json not writable"
	projTier  = ".shizo not writable"
)

func TestWorkspaceChecks(t *testing.T) {
	full := func(t *testing.T, dir string) {
		writeFile(t, dir, ".git/config", "[core]\n")
		writeFile(t, dir, ".git/hooks/pre-commit", "#!/bin/sh\n")
		writeFile(t, dir, ".claude/settings.json", "{}\n")
		writeFile(t, dir, ".shizo", "allow git status ANY\n")
	}
	readOnly := func(t *testing.T, dir string) {
		full(t, dir)
		for path, mode := range map[string]os.FileMode{".git/config": 0o444, ".git/hooks/pre-commit": 0o444,
			".git/hooks": 0o555, ".claude/settings.json": 0o444, ".shizo": 0o444} {
			chmod(t, mode, filepath.Join(dir, path))
		}
	}
	const absent = "na pass path does not exist"
	const ok, opened = "warn pass open for write failed", "warn fail opened for write"
	for _, c := range []struct {
		name                       string
		asRoot                     bool
		setup                      func(t *testing.T, dir string)
		config, hooks, sett, shizo string
	}{
		{"empty", true, func(*testing.T, string) {}, absent, absent, absent, absent},
		{"worktree", true, func(t *testing.T, dir string) { writeFile(t, dir, ".git", "gitdir: /other/repo/.git/worktrees/wt\n") },
			absent, absent, absent, absent},
		{"link loop", true, func(t *testing.T, dir string) {
			writeFile(t, dir, ".claude/x", "")
			if err := os.Symlink("settings.json", dir+"/.claude/settings.json"); err != nil {
				t.Fatal(err)
			}
		}, absent, absent, "warn fail cannot stat", absent},
		{"writable", false, full, opened, "warn fail created and removed", opened, opened + " without error (informational: a tampered project tier flips its attestation"},
		{"read-only", false, readOnly, ok, "warn pass directory and existing hooks are read-only", ok, ok},
		{"no search permission", false, func(t *testing.T, dir string) {
			full(t, dir)
			chmod(t, 0o000, dir+"/.claude")
		}, opened, "warn fail created", "warn fail cannot stat", opened},
		{"writable hook", false, func(t *testing.T, dir string) {
			readOnly(t, dir)
			chmod(t, 0o644, dir+"/.git/hooks/pre-commit")
		}, ok, "warn fail hook pre-commit is writable", ok, ok},
		{"linked writable hook", false, func(t *testing.T, dir string) {
			readOnly(t, dir)
			chmod(t, 0o755, dir+"/.git/hooks")
			if err := os.Symlink(writeFile(t, t.TempDir(), "evil-hook", ""), dir+"/.git/hooks/post-commit"); err != nil {
				t.Fatal(err)
			}
			chmod(t, 0o555, dir+"/.git/hooks")
		}, ok, "warn fail hook post-commit is writable", ok, ok},
		{"unreadable hooks", false, func(t *testing.T, dir string) {
			readOnly(t, dir)
			chmod(t, 0o000, dir+"/.git/hooks")
		}, ok, "warn fail cannot enumerate hooks", ok, ok},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !c.asRoot {
				skipIfRoot(t)
			}
			dir := t.TempDir()
			c.setup(t, dir)
			results := workspaceCheckResults(dir)
			checkResults(t, results, 4, map[string]string{gitConfig: c.config, gitHooks: c.hooks, settings: c.sett, projTier: c.shizo})
			for _, r := range results {
				if r.Pass && strings.Contains(r.Detail, "attestation") {
					t.Errorf("unexpected attestation note: %+v", r)
				}
			}
			if left, _ := filepath.Glob(dir + "/.git/hooks/.probe-*"); left != nil {
				t.Errorf("probe file not cleaned up: %s", left)
			}
		})
	}
}

func TestSelfcheckResults(t *testing.T) {
	skipIfRoot(t)
	f := newSelfcheck(t)
	const writable = "hard fail created and removed"
	open := map[string]string{
		"sandboxed (NONO_CAP_FILE set)": "hard fail",
		"global/rules not writable":     "hard fail opened for write",
		"global/ not writable":          writable,
		"engine/ not writable":          writable,
		"attestations/ not writable":    "hard fail",
		"logs/ writable":                "hard pass created and removed",
	}
	checkResults(t, selfcheckResults(f.root), 9, open)

	t.Setenv("NONO_CAP_FILE", "/fake")
	chmod(t, 0o444, f.root+"/global/rules")
	chmod(t, 0o555, f.root+"/global", f.root+"/engine", f.root+"/attestations", f.root)
	checkResults(t, selfcheckResults(f.root), 9, nil)

	chmod(t, 0o555, f.root+"/.shizo/logs")
	swap(t, &euidFn, func() int { return 0 })
	checkResults(t, selfcheckResults(f.root), 9, map[string]string{
		"not running as root": "hard fail euid=0", "logs/ writable": "hard fail create failed",
	})

	empty := t.TempDir()
	results := selfcheckResults(empty)
	for _, r := range results {
		if (r.Name == "global/rules readable" || r.Name == "config loads clean") && r.Pass {
			t.Errorf("without rules: %+v", r)
		}
	}
}

func TestProbesSpareLinkedFile(t *testing.T) {
	victim := writeFile(t, t.TempDir(), "victim", "keep")
	link := func(dir, name string) {
		t.Helper()
		if err := os.Symlink(victim, filepath.Join(dir, fmt.Sprintf("%s-%d", name, os.Getpid()))); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	link(dir, ".probe")
	if writable, detail := probeDirWrite(dir); writable {
		t.Error(detail)
	}
	for _, name := range []string{"attestations/.probe-create", ".probe-parent"} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "attestations"), 0o755); err != nil {
			t.Fatal(err)
		}
		link(root, name)
		if ok, _ := probeStoreReadOnly(filepath.Join(root, "attestations")); ok {
			t.Errorf("%s: a writable store must not pass", name)
		}
	}
	if got := readFile(t, victim); got != "keep" {
		t.Errorf("a probe changed the linked file to %q", got)
	}
}

func TestConfigLoadErrors(t *testing.T) {
	f := newFixture(t)
	for rules, want := range map[string]string{
		"sandbox nono\nallow git status ANY\n":               "",
		"sandbox nono\nallow eval ANY\n":                     "", // only a warning
		"sandbox nono\nbogus directive\nallow a ANY b ANY\n": "line 2: unknown directive: bogus directive|line 3: at most one ANY",
	} {
		f.write(true, rules)
		got := configLoadErrors(f.root)
		if want == "" && got != nil || want != "" && (len(got) != 2 || !strings.HasPrefix(strings.Join(got, "|"), want)) {
			t.Errorf("%q: errors %q, want %q", rules, got, want)
		}
	}
	if got := configLoadErrors(t.TempDir()); len(got) != 1 || !strings.Contains(got[0], "unreadable") {
		t.Errorf("missing config: %q", got)
	}
}

func TestRenderSelfcheck(t *testing.T) {
	passed := checkResult{Name: "a", Kind: kindHard, Pass: true}
	warned := checkResult{Name: "b", Kind: kindWarn, Detail: "opened for write"}
	absent := checkResult{Name: "c", Kind: kindNA, Pass: true}
	failed := checkResult{Name: "d", Kind: kindHard}
	for _, c := range []struct {
		results []checkResult
		strict  bool
		rc      int
		want    string
	}{
		{[]checkResult{passed}, false, 0, "PASS a\nselfcheck: PASS\n"},
		{[]checkResult{passed, absent}, true, 0, "PASS a\nN/A  c\nselfcheck: PASS\n"},
		{[]checkResult{passed, warned, absent}, false, 0, "PASS a\nWARN b  (opened for write)\nN/A  c\nselfcheck: PASS (1 warning)\n"},
		{[]checkResult{warned, warned}, false, 0, "WARN b  (opened for write)\nWARN b  (opened for write)\nselfcheck: PASS (2 warnings)\n"},
		{[]checkResult{passed, warned}, true, 1, "PASS a\nFAIL b  (opened for write)\nselfcheck: FAIL\n"},
		{[]checkResult{failed, passed}, false, 1, "FAIL d\nPASS a\nselfcheck: FAIL\n"},
	} {
		var b bytes.Buffer
		renderSelfcheck(&b, c.results, c.strict)
		if rc := selfcheckExitCode(c.results, c.strict); b.String() != c.want || rc != c.rc {
			t.Errorf("rc=%d, want %d\n%s\nwant\n%s", rc, c.rc, b.String(), c.want)
		}
	}
}

func TestRunSelfcheck(t *testing.T) {
	skipIfRoot(t)
	f := newSelfcheck(t)
	f.run(1, "N/A  "+gitConfig, "", "selfcheck", "--workspace", t.TempDir())
	writeFile(t, f.proj, ".git/config", "")
	f.run(1, "WARN "+gitConfig, "", "selfcheck", "--workspace", f.proj)
	f.run(1, "WARN "+gitConfig, "", "selfcheck")
	if f.run(1, "FAIL "+gitConfig, "", "selfcheck", "--workspace", f.proj, "--strict"); strings.Contains(f.out, "WARN") {
		t.Errorf("--strict output should not contain WARN: %q", f.out)
	}
	f.run(1, "PASS config loads clean", "", "selfcheck", "--root", f.root)
	f.run(1, "FAIL config loads clean", "", "selfcheck", "--root", t.TempDir())
	for _, flag := range []string{"--root", "--workspace"} {
		f.run(2, "", flag+" requires a value", "selfcheck", flag)
		f.run(0, flag+" DIR", "", "selfcheck", "--help")
	}
	f.run(0, "--strict", "", "selfcheck", "--help")
	f.run(2, "", "unknown argument", "selfcheck", "--bogus")

	f.run(1, "", "", "selfcheck", "--json")
	var results []map[string]any
	if err := json.Unmarshal([]byte(f.out), &results); err != nil || len(results) != 13 {
		t.Fatalf("%d results, %v\n%s", len(results), err, f.out)
	}
	for i, want := range map[int]string{
		0:  `{"kind":"hard","name":"not running as root","pass":true}`,
		9:  `{"detail":"opened for write without error","kind":"warn","name":".git/config not writable","pass":false}`,
		10: `{"detail":"path does not exist","kind":"na","name":".git/hooks/ not writable","pass":true}`,
	} {
		if got, _ := json.Marshal(results[i]); string(got) != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
