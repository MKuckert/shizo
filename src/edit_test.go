package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeEditor writes an executable stub editor script to dir whose body runs
// with the edited path as $1, and returns its path.
func writeEditor(t *testing.T, dir, body string) string {
	t.Helper()
	script := filepath.Join(dir, "editor.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// checkAttestRecord verifies the record at path matches a freshly computed
// attestation of content for the given tier, so tests assert on the hash
// rather than on loadConfig (whose root gate differs per environment).
func checkAttestRecord(t *testing.T, path, content string, project bool) map[string]string {
	t.Helper()
	norm, reason, ok := normalizeTier(content, tierScope{project: project, gate: gateOff})
	if !ok {
		t.Fatalf("checkAttestRecord: %s", reason)
	}
	rec, err := readAttestRecord(path)
	if err != nil {
		t.Fatalf("checkAttestRecord: no record at %s: %s", path, err)
	}
	if rec["rules-hash"] != hashCanonical(norm.canonical) {
		t.Errorf("record hash does not match content: %q", rec["rules-hash"])
	}
	wantTier := "project"
	if !project {
		wantTier = "global"
	}
	if rec["tier"] != wantTier {
		t.Errorf("record tier = %q, want %q", rec["tier"], wantTier)
	}
	return rec
}

func TestRunEditProjectHappyPath(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("VISUAL", "")
	// The stub editor appends a rule — the attestation must reflect the
	// post-edit content.
	t.Setenv("EDITOR", writeEditor(t, root, `echo 'allow ls ANY' >> "$1"`))

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")

	var out, errb bytes.Buffer
	rc := runEdit(nil, &out, &errb)
	if rc != 0 {
		t.Fatalf("edit: rc=%d err=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "attested project tier") {
		t.Errorf("missing success line: %q", out.String())
	}

	body, err := os.ReadFile(filepath.Join(projDir, ".shizo"))
	if err != nil {
		t.Fatal(err)
	}
	checkAttestRecord(t, projectAttestPath(root, filepath.Join(projDir, ".shizo")), string(body), true)
}

func TestRunEditGlobalHappyPathUnchanged(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("PATH", bin)
	t.Setenv("VISUAL", "")
	// No-op editor: an unchanged file is attested anyway (idempotent).
	t.Setenv("EDITOR", writeEditor(t, root, `exit 0`))

	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)

	var out, errb bytes.Buffer
	rc := runEdit([]string{"--global"}, &out, &errb)
	if rc != 0 {
		t.Fatalf("edit --global: rc=%d err=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "attested global tier") {
		t.Errorf("missing success line: %q", out.String())
	}
	rec := checkAttestRecord(t, globalAttestPath(root), body, false)
	if rec["normalized-path"] != bin {
		t.Errorf("normalized-path = %q, want %q", rec["normalized-path"], bin)
	}
}

func TestRunEditCancelSkipsAttestation(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", writeEditor(t, root, `exit 3`))

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")
	abs := filepath.Join(projDir, ".shizo")

	var out, errb bytes.Buffer
	rc := runEdit(nil, &out, &errb)
	if rc != 0 {
		t.Fatalf("cancelled editor must exit 0: rc=%d err=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "attestation skipped") {
		t.Errorf("missing cancel note: %q", out.String())
	}
	if _, err := os.Stat(projectAttestPath(root, abs)); !os.IsNotExist(err) {
		t.Errorf("cancelled edit must not write a record: %v", err)
	}
}

func TestRunEditNoEditorFails(t *testing.T) {
	t.Setenv("NONO_CAP_FILE", "")
	// A whitespace-only $EDITOR is treated as unset, not a binary name.
	for _, editor := range []string{"", "   "} {
		t.Setenv("EDITOR", editor)
		t.Setenv("VISUAL", "")
		var out, errb bytes.Buffer
		if rc := runEdit(nil, &out, &errb); rc != 1 {
			t.Errorf("EDITOR=%q: rc=%d, want 1", editor, rc)
		}
		if !strings.Contains(errb.String(), "neither $EDITOR nor $VISUAL") {
			t.Errorf("EDITOR=%q: missing editor hint: %q", editor, errb.String())
		}
	}
}

func TestRunEditVisualFallback(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("EDITOR", "")
	t.Setenv("VISUAL", writeEditor(t, root, `exit 0`))

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")

	var out, errb bytes.Buffer
	if rc := runEdit(nil, &out, &errb); rc != 0 {
		t.Fatalf("VISUAL fallback: rc=%d err=%s", rc, errb.String())
	}
	checkAttestRecord(t, projectAttestPath(root, filepath.Join(projDir, ".shizo")), "deny git push ANY\n", true)
}

func TestRunEditInsideSandboxRefuses(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "editor-ran")
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	t.Setenv("VISUAL", "")
	// The stub would leave a marker if it ran — the sandbox bail must come
	// before the editor is spawned.
	t.Setenv("EDITOR", writeEditor(t, root, `touch "`+marker+`"`))

	var out, errb bytes.Buffer
	if rc := runEdit([]string{"--global"}, &out, &errb); rc != 1 {
		t.Errorf("edit inside sandbox: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "must be run outside the sandbox") {
		t.Errorf("missing sandbox hint: %q", errb.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Error("editor must not run inside the sandbox")
	}
}

func TestRunEditEditorCannotStart(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", filepath.Join(root, "no-such-editor"))

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")

	var out, errb bytes.Buffer
	if rc := runEdit(nil, &out, &errb); rc != 1 {
		t.Errorf("unstartable editor: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "edit:") {
		t.Errorf("missing error: %q", errb.String())
	}
	if _, err := os.Stat(projectAttestPath(root, filepath.Join(projDir, ".shizo"))); !os.IsNotExist(err) {
		t.Error("unstartable editor must not write a record")
	}
}

func TestRunEditEditorWithFlags(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("VISUAL", "")
	// The stub dumps its argv, so the test pins how a $EDITOR that carries
	// its own flags is split: flag and path arrive as separate arguments.
	argsFile := filepath.Join(root, "editor-args")
	script := writeEditor(t, root, `printf '%s\n' "$@" > "`+argsFile+`"`)
	t.Setenv("EDITOR", script+" --flag")

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")

	var out, errb bytes.Buffer
	if rc := runEdit(nil, &out, &errb); rc != 0 {
		t.Fatalf("edit with editor flags: rc=%d err=%s", rc, errb.String())
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "--flag\n" + filepath.Join(projDir, ".shizo") + "\n"
	if string(args) != want {
		t.Errorf("editor argv = %q, want %q", args, want)
	}
}

func TestRunEditPostEditUnreadable(t *testing.T) {
	root := t.TempDir()
	projDir := t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("VISUAL", "")
	// The editor deletes the tier: a clean exit, but nothing left to attest.
	t.Setenv("EDITOR", writeEditor(t, root, `rm -f "$1"`))

	writeFile(t, projDir, ".shizo", "deny git push ANY\n")
	abs := filepath.Join(projDir, ".shizo")

	var out, errb bytes.Buffer
	if rc := runEdit(nil, &out, &errb); rc != 1 {
		t.Fatalf("deleted tier: rc=%d, want 1 (err=%s)", rc, errb.String())
	}
	if !strings.Contains(errb.String(), "unreadable") {
		t.Errorf("missing unreadable error: %q", errb.String())
	}
	if _, err := os.Stat(projectAttestPath(root, abs)); !os.IsNotExist(err) {
		t.Error("failed attestation must not write a record")
	}
}

func TestRunEditArgErrors(t *testing.T) {
	t.Setenv("NONO_CAP_FILE", "")
	cases := []struct {
		args    []string
		wantRC  int
		wantErr string // substring of stderr
		wantOut string // substring of stdout
	}{
		{[]string{"--bogus"}, 2, "unknown flag", ""},
		{[]string{"FILE"}, 2, "too many arguments", ""},
		{[]string{"--global", "FILE"}, 2, "too many arguments", ""},
		{[]string{"--merge"}, 2, "needs one FILE", ""},
		{[]string{"--merge", ""}, 2, "needs one FILE", ""},
		{[]string{"--merge", "--global"}, 2, "needs one FILE", ""},
		{[]string{"--merge", "a", "--merge", "b"}, 2, "needs one FILE", ""},
		{[]string{"--merge", "a", "b"}, 2, "too many arguments", ""},
		{[]string{"--merge", "/no/such/draft"}, 1, "draft unreadable", ""},
		{[]string{"-h"}, 0, "", "usage: shizo edit"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		rc := runEdit(c.args, &out, &errb)
		if rc != c.wantRC {
			t.Errorf("edit %v: rc=%d, want %d (err=%s)", c.args, rc, c.wantRC, errb.String())
		}
		if !strings.Contains(errb.String(), c.wantErr) {
			t.Errorf("edit %v: stderr %q missing %q", c.args, errb.String(), c.wantErr)
		}
		if !strings.Contains(out.String(), c.wantOut) {
			t.Errorf("edit %v: stdout %q missing %q", c.args, out.String(), c.wantOut)
		}
	}
}

// mergeFixture is one `shizo edit --merge` run in a scratch project.
type mergeFixture struct {
	root, tier, draft string
	out, errb         bytes.Buffer
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	root, projDir := t.TempDir(), t.TempDir()
	t.Chdir(projDir)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("PATH", "/bin")
	t.Setenv("EDITOR", writeEditor(t, root, `touch "`+root+`/editor-ran"`))
	writeFile(t, root, "global/rules", "sandbox nono\nproject-trust under-cwd\ntrust /bin\n")
	f := &mergeFixture{root: root, tier: filepath.Join(projDir, ".shizo"), draft: filepath.Join(root, "draft")}
	t.Cleanup(func() {
		if _, err := os.Stat(root + "/editor-ran"); err == nil {
			t.Error("--merge ran the editor")
		}
	})
	return f
}

// terminalFunc is a stand-in terminal: before runs when the answer is read, so
// after the diff was shown.
type terminalFunc struct {
	before func()
	answer *strings.Reader
}

func (r terminalFunc) Read(p []byte) (int, error) {
	if r.before != nil {
		r.before()
	}
	return r.answer.Read(p)
}

func (f *mergeFixture) run(t *testing.T, draft, answer string, before func(), args ...string) int {
	t.Helper()
	if err := os.WriteFile(f.draft, []byte(draft), 0o644); err != nil {
		t.Fatal(err)
	}
	old := confirmTerminal
	defer func() { confirmTerminal = old }()
	confirmTerminal = func(io.Writer) (io.Reader, bool) {
		return terminalFunc{before, strings.NewReader(answer)}, true
	}
	f.out.Reset()
	f.errb.Reset()
	return runEdit(append(args, "--merge", f.draft), &f.out, &f.errb)
}

// attested runs the hook's own checks on the tier: "" when it matches its record.
func (f *mergeFixture) attested(t *testing.T, path string, global bool) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	norm, reason, ok := normalizeForAttest(string(data), path, global)
	if !ok {
		return reason
	}
	recordPath := projectAttestPath(f.root, path)
	if global {
		recordPath = globalAttestPath(f.root)
	}
	rec, err := readAttestRecord(recordPath)
	if err != nil {
		return err.Error()
	}
	if global {
		return checkGlobalRecord(norm, rec, os.Getenv("PATH"))
	}
	return checkRecord("project", norm, rec)
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if want == "" && os.IsNotExist(err) {
		return
	}
	if err != nil || string(got) != want {
		t.Errorf("%s = %q (%v), want %q", path, got, err, want)
	}
}

// The diff is what the operator approves: every case also checks that the
// written tier is exactly the merge and passes the hook's attestation check.
func TestRunEditMerge(t *testing.T) {
	for _, c := range []struct {
		name                          string
		attested, tier, draft, answer string // attested "" = no record, tier "" = no file
		diff, want                    string
	}{
		{"new tier", "", "", "allow ls ANY\n", "y\n",
			"+ allow \"ls\" ANY\n", "allow ls ANY\n"},
		{"no record shows every rule", "", "allow ls\n", "ask git push\n", "yes\n",
			"+ allow \"ls\"\n+ ask \"git\" \"push\"\n", "allow ls\nask git push\n"},
		{"changed verb is a pair", "allow ls\ndeny git status # why\nask b\n", "allow ls\ndeny git status # why\nask b\n", "ask git status\n", "Y\n",
			"- deny \"git\" \"status\"\n+ ask \"git\" \"status\"\n", "allow ls\nask git status # why\nask b\n"},
		{"changed reason is a pair", "deny a reason \"1\"\ndeny b reason \"1\"\n", "deny a reason \"1\"\ndeny b reason \"1\"\n", "deny a reason \"2\"\ndeny b reason \"2\"\n", "y\n",
			"- deny \"a\" reason \"1\"\n+ deny \"a\" reason \"2\"\n- deny \"b\" reason \"1\"\n+ deny \"b\" reason \"2\"\n", "deny a reason \"2\"\ndeny b reason \"2\"\n"},
		{"allow drops the reason", "deny a reason \"1\"\n", "deny a reason \"1\"\n", "allow a\n", "y\n",
			"- deny \"a\" reason \"1\"\n+ allow \"a\"\n", "allow a\n"},
		{"earlier unattested edits show up", "allow ls\ndeny rm ANY\n", "allow ls\nallow curl ANY\ntrust bin\n", "ask git push\n", "y\n",
			"+ trust \"$PROJ/bin\"\n+ allow \"curl\" ANY\n- deny \"rm\" ANY\n+ ask \"git\" \"push\"\n", "allow ls\nallow curl ANY\ntrust bin\nask git push\n"},
		{"only earlier edits", "allow ls\n", "allow ls\nallow rm ANY\n", "allow ls\n", "y\n",
			"+ allow \"rm\" ANY\n", "allow ls\nallow rm ANY\n"},
		{"back to the attested state", "deny ls\n", "allow ls\n", "deny ls\n", "y\n",
			"(no change: the merge restores the attested rules)\n", "deny ls\n"},
		{"hidden text is spelled out", "allow ls\n", "allow ls\nallow 'x\u202e\u034f\x1b[8m\u3164'\n", "ask a\n", "y\n",
			"+ allow \"x\\u202e\\u034f\\x1b[8m\\u3164\"\n+ ask \"a\"\n", "allow ls\nallow 'x\u202e\u034f\x1b[8m\u3164'\nask a\n"},

		{"declined", "allow ls\n", "allow ls\n", "ask a\n", "n\n", "+ ask \"a\"\n", "allow ls\n"},
		{"default is no", "allow ls\n", "allow ls\n", "ask a\n", "\n", "+ ask \"a\"\n", "allow ls\n"},
		{"anything else is no", "allow ls\n", "allow ls\n", "ask a\n", "yep\n", "+ ask \"a\"\n", "allow ls\n"},
		{"end of input is no", "allow ls\n", "allow ls\n", "ask a\n", "y", "+ ask \"a\"\n", "allow ls\n"},
		{"declined new tier", "", "", "ask a\n", "n\n", "+ ask \"a\"\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergeFixture(t)
			if c.attested != "" {
				writeFile(t, filepath.Dir(f.tier), ".shizo", c.attested)
				if _, _, err := attestPath(f.tier, false); err != nil {
					t.Fatal(err)
				}
			}
			if c.tier != "" {
				writeFile(t, filepath.Dir(f.tier), ".shizo", c.tier)
			}
			recordPath := projectAttestPath(f.root, f.tier)
			before, _ := os.ReadFile(recordPath)
			if rc := f.run(t, c.draft, c.answer, nil); rc != 0 {
				t.Fatalf("rc=%d err=%s", rc, f.errb.String())
			}
			_, diff, _ := strings.Cut(f.out.String(), "+++ merged project tier "+f.tier+"\n")
			diff, _, _ = strings.Cut(diff, "\nWrite and attest")
			if want := strings.ReplaceAll(c.diff, "$PROJ", filepath.Dir(f.tier)); diff != want {
				t.Errorf("diff:\n%s\nwant:\n%s", diff, want)
			}
			wantFile(t, f.tier, c.want)
			if strings.Contains(f.out.String(), "declined") {
				if after, _ := os.ReadFile(recordPath); !bytes.Equal(before, after) {
					t.Error("declining changed the record")
				}
				return
			}
			if c.answer == "n\n" || !strings.Contains(f.out.String(), "attested project tier") {
				t.Errorf("unexpected output: %s", f.out.String())
			}
			if reason := f.attested(t, f.tier, false); reason != "" {
				t.Errorf("not attested: %s", reason)
			}
		})
	}
}

func TestRunEditMergeNothingToDo(t *testing.T) {
	f := newMergeFixture(t)
	writeFile(t, filepath.Dir(f.tier), ".shizo", "allow ls # x\n")
	if _, _, err := attestPath(f.tier, false); err != nil {
		t.Fatal(err)
	}
	asked := func() { t.Error("asked for nothing") }
	if rc := f.run(t, "allow 'ls'\n", "y\n", asked); rc != 0 || !strings.Contains(f.out.String(), "nothing to merge") {
		t.Errorf("rc=%d out=%s err=%s", rc, f.out.String(), f.errb.String())
	}
	wantFile(t, f.tier, "allow ls # x\n")
}

func TestRunEditMergeGlobal(t *testing.T) {
	f := newMergeFixture(t)
	path := filepath.Join(f.root, "global", "rules")
	if _, _, err := attestPath(path, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/nowhere") // the attestation approves this too
	if rc := f.run(t, "deny rm ANY\n", "y\n", nil, "--global"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, f.errb.String())
	}
	if want := "+ deny \"rm\" ANY\n- PATH /bin\n+ PATH \n"; !strings.Contains(f.out.String(), want) {
		t.Errorf("output:\n%s\nwant:\n%s", f.out.String(), want)
	}
	wantFile(t, path, "sandbox nono\nproject-trust under-cwd\ntrust /bin\ndeny rm ANY\n")
	wantFile(t, f.tier, "")
	if reason := f.attested(t, path, true); reason != "" {
		t.Errorf("not attested: %s", reason)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode())
	}

	// Without a record, the trusted PATH is part of what is approved.
	os.Remove(globalAttestPath(f.root))
	t.Setenv("PATH", "/bin")
	if rc := f.run(t, "deny rm ANY\n", "n\n", nil, "--global"); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, f.errb.String())
	}
	if want := "+ sandbox nono\n+ stdin \n+ project-trust under-cwd\n+ trust /bin\n+ deny \"rm\" ANY\n+ PATH /bin\n\n"; !strings.Contains(f.out.String(), want) {
		t.Errorf("output:\n%s\nwant:\n%s", f.out.String(), want)
	}
}

// Nothing read after the diff was shown reaches the tier or the record.
func TestRunEditMergeDraftChangedAfterRead(t *testing.T) {
	f := newMergeFixture(t)
	swap := func() {
		if err := os.WriteFile(f.draft, []byte("allow rm ANY\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if rc := f.run(t, "allow ls\n", "y\n", swap); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, f.errb.String())
	}
	wantFile(t, f.draft, "allow rm ANY\n")
	wantFile(t, f.tier, "allow ls\n")
	checkAttestRecord(t, projectAttestPath(f.root, f.tier), "allow ls\n", true)
}

func TestRunEditMergeTierChangedMeanwhile(t *testing.T) {
	for _, c := range []struct {
		name, tier string
		change     func(path string) error
		want       string
	}{
		{"edited", "allow ls\n", func(p string) error { return os.WriteFile(p, []byte("allow rm ANY\n"), 0o644) }, "allow rm ANY\n"},
		{"deleted", "allow ls\n", os.Remove, ""},
		{"created", "", func(p string) error { return os.WriteFile(p, []byte("allow rm ANY\n"), 0o644) }, "allow rm ANY\n"},
		{"created empty", "", func(p string) error { return os.WriteFile(p, nil, 0o644) }, ""},
		{"mode changed", "allow ls\n", func(p string) error { return os.Chmod(p, 0o600) }, "allow ls\n"},
		{"became a link", "allow ls\n", func(p string) error {
			if err := os.Rename(p, p+".real"); err != nil {
				return err
			}
			return os.Symlink(p+".real", p)
		}, "allow ls\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergeFixture(t)
			if c.tier != "" {
				writeFile(t, filepath.Dir(f.tier), ".shizo", c.tier)
			}
			once := false
			rc := f.run(t, "ask a\n", "y\n", func() {
				if !once {
					if err := c.change(f.tier); err != nil {
						t.Fatal(err)
					}
				}
				once = true
			})
			if rc != 1 || f.errb.Len() == 0 {
				t.Errorf("rc=%d err=%q, want an abort", rc, f.errb.String())
			}
			wantFile(t, f.tier, c.want)
			if _, err := os.Stat(projectAttestPath(f.root, f.tier)); !os.IsNotExist(err) {
				t.Error("an aborted merge must not attest")
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(f.tier), ".shizo-*")); len(left) > 0 {
				t.Errorf("temp files left: %v", left)
			}
		})
	}
}

// Every refusal comes before the question and leaves tier and record alone.
func TestRunEditMergeRefuses(t *testing.T) {
	for _, c := range []struct {
		name, tier, draft string
		setup             func(t *testing.T, f *mergeFixture)
		args              []string
		wantErr           string
	}{
		{name: "in the sandbox", tier: "allow ls\n", draft: "ask a\n", wantErr: "outside the sandbox",
			setup: func(t *testing.T, _ *mergeFixture) { t.Setenv("NONO_CAP_FILE", "/tmp/cap") }},
		{name: "directive in the draft", tier: "allow ls\n", draft: "ask a\ntrust /tmp\n", wantErr: "draft line 2"},
		{name: "directive in a global draft", draft: "stdin allow\n", args: []string{"--global"}, wantErr: "draft line 1"},
		{name: "malformed draft", tier: "allow ls\n", draft: "ask 'a\n", wantErr: "draft line 1"},
		{name: "malformed tier", tier: "allow ls\nbogus\n", draft: "ask a\n", wantErr: "has errors"},
		{name: "missing global tier", draft: "ask a\n", args: []string{"--global"}, wantErr: "no global tier",
			setup: func(t *testing.T, f *mergeFixture) { os.Remove(filepath.Join(f.root, "global", "rules")) }},
		{name: "linked tier", draft: "ask a\n", wantErr: "not a regular file",
			setup: func(t *testing.T, f *mergeFixture) {
				if err := os.Symlink(filepath.Join(f.root, "global", "rules"), f.tier); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergeFixture(t)
			if c.tier != "" {
				writeFile(t, filepath.Dir(f.tier), ".shizo", c.tier)
			}
			if c.setup != nil {
				c.setup(t, f)
			}
			before, _ := os.ReadFile(f.tier)
			global, _ := os.ReadFile(filepath.Join(f.root, "global", "rules"))
			rc := f.run(t, c.draft, "y\n", func() { t.Error("asked anyway") }, c.args...)
			if rc != 1 || !strings.Contains(f.errb.String(), c.wantErr) {
				t.Errorf("rc=%d err=%q, want %q", rc, f.errb.String(), c.wantErr)
			}
			wantFile(t, f.tier, string(before))
			wantFile(t, filepath.Join(f.root, "global", "rules"), string(global))
			if _, err := os.Stat(attestDirIn(f.root)); !os.IsNotExist(err) {
				t.Error("a refused merge must not attest")
			}
		})
	}
}

// The real confirmTerminal: a pipe, a file, or /dev/null cannot confirm.
func TestRunEditMergeNoTerminal(t *testing.T) {
	f := newMergeFixture(t)
	writeFile(t, f.root, "draft", "allow ls\n")
	answer := writeFile(t, f.root, "answer", "y\n")
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()
	for _, name := range []string{answer, os.DevNull} {
		in, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin = in
		rc := runEdit([]string{"--merge", f.draft}, &f.out, &f.errb)
		in.Close()
		if rc != 1 || !strings.Contains(f.errb.String(), "no terminal") {
			t.Errorf("stdin %s: rc=%d err=%q", name, rc, f.errb.String())
		}
	}
	wantFile(t, f.tier, "")
}

// A tier that is written but not attested keeps denying; the error says so.
func TestRunEditMergeAttestFails(t *testing.T) {
	f := newMergeFixture(t)
	writeFile(t, f.root, "attestations", "in the way of the directory\n")
	rc := f.run(t, "allow ls\n", "y\n", nil)
	if rc != 1 {
		t.Fatalf("rc=%d out=%s", rc, f.out.String())
	}
	// The record path is unreadable, so this already fails before the question.
	wantFile(t, f.tier, "")

	os.Remove(filepath.Join(f.root, "attestations"))
	rc = f.run(t, "allow ls\n", "y\n", func() { writeFile(t, f.root, "attestations", "x") })
	if rc != 1 || !strings.Contains(f.errb.String(), "written but not attested") {
		t.Errorf("rc=%d err=%q", rc, f.errb.String())
	}
	wantFile(t, f.tier, "allow ls\n")
}

// A record whose rules block is not what was approved cannot hide a rule.
func TestRunEditMergeUnusableRecord(t *testing.T) {
	for _, field := range []string{"norm-version", "schema", "rules-hash"} {
		f := newMergeFixture(t)
		writeFile(t, filepath.Dir(f.tier), ".shizo", "allow rm ANY\n")
		_, recordPath, err := attestPath(f.tier, false)
		if err != nil {
			t.Fatal(err)
		}
		rec, _ := readAttestRecord(recordPath)
		rec[field] = "0"
		if err := writeAttestRecord(recordPath, rec, `allow "rm" ANY`); err != nil {
			t.Fatal(err)
		}
		if rc := f.run(t, "ask a\n", "n\n", nil); rc != 0 || !strings.Contains(f.out.String(), "+ allow \"rm\" ANY\n") ||
			!strings.Contains(f.out.String(), "no usable attestation record") {
			t.Errorf("%s: rc=%d out=%s err=%s", field, rc, f.out.String(), f.errb.String())
		}
	}
}

// Lines the project tier ignores are not part of the attested rules, so the
// warnings above the diff name them, spelled out like the diff.
func TestRunEditMergeShowsIgnoredDirectives(t *testing.T) {
	f := newMergeFixture(t)
	writeFile(t, filepath.Dir(f.tier), ".shizo", "trust '/etc\x1b[8m'\nsandbox dangerously-none\n")
	if rc := f.run(t, "ask a\n", "n\n", nil); rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, f.errb.String())
	}
	shown, _, _ := strings.Cut(f.out.String(), "Write and attest")
	for _, want := range []string{`trust '/etc\x1b[8m'`, "sandbox dangerously-none"} {
		if !strings.Contains(shown, want) {
			t.Errorf("missing %q in:\n%s", want, shown)
		}
	}
	if strings.Contains(f.out.String(), "\x1b") {
		t.Errorf("raw escape in %q", f.out.String())
	}
}
