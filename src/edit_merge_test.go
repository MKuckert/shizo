package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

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

func newMergeFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.WriteTier(true, "sandbox nono\nproject-trust under-cwd\ntrust $BIN\n")
	f.Setenv("EDITOR", f.editor(`: > "`+f.Root+`/editor-ran"`))
	t.Cleanup(func() {
		if testenv.Exists(f.Root + "/editor-ran") {
			t.Error("--merge ran the editor")
		}
	})
	return f
}

func (f *fixture) merge(rc int, out, err, draft, answer string, before func(), args ...string) {
	f.Helper()
	testenv.WriteFile(f.T, f.Root, "draft", draft)
	testenv.Swap(f.T, &confirmTerminal, func(io.Writer) (io.Reader, bool) {
		return terminalFunc{before, strings.NewReader(answer)}, true
	})
	f.run(rc, out, err, append([]string{"edit", "--merge", f.Root + "/draft"}, args...)...)
}

func (f *fixture) holds(global bool, want string) {
	f.Helper()
	got, err := os.ReadFile(f.tier(global).Path)
	if string(got) != f.Expand(want) || err != nil && !os.IsNotExist(err) {
		f.Errorf("tier = %q (%v), want %q", got, err, want)
	}
}

func (f *fixture) attested(global bool) {
	f.Helper()
	tier, err := f.tier(global).Read()
	if err == nil {
		err = gate.CheckRecord(tier, f.record(global))
	}
	if err != nil {
		f.Errorf("not attested: %s", err)
	}
}

func TestRunEditMerge(t *testing.T) {
	for _, c := range []struct {
		name                          string
		attested, tier, draft, answer string
		diff, want                    string
	}{
		{"new tier", "", "", "allow ls ANY\n", "y\n",
			"+ allow \"ls\" ANY\n", "allow ls ANY\n"},
		{"no record shows every rule", "", "allow ls\n", "ask git push\n", "yes\n",
			"+ allow \"ls\"\n+ ask \"git\" \"push\"\n", "allow ls\nask git push\n"},
		{"default deny stays", "default deny\nallow ls\n", "default deny\nallow ls\n", "ask a\n", "y\n",
			"+ ask \"a\"\n", "default deny\nallow ls\nask a\n"},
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
			f := newMergeFixture(t).install("", c.attested)
			if c.tier != "" {
				f.WriteTier(false, c.tier)
			}
			before, _ := f.tier(false).Record()
			f.merge(0, "", "", c.draft, c.answer, nil)
			_, diff, _ := strings.Cut(f.out, "+++ merged project tier "+f.tier(false).Path+"\n")
			diff, _, _ = strings.Cut(diff, "\nWrite and attest")
			if diff != f.Expand(c.diff) {
				t.Errorf("diff:\n%s\nwant:\n%s", diff, f.Expand(c.diff))
			}
			f.holds(false, c.want)
			if strings.Contains(f.out, "declined") {
				if after, _ := f.tier(false).Record(); !reflect.DeepEqual(before, after) {
					t.Error("declining changed the record")
				}
				return
			}
			if c.answer == "n\n" || !strings.Contains(f.out, "attested project tier") {
				t.Errorf("unexpected output: %s", f.out)
			}
			f.attested(false)
		})
	}
}

func TestRunEditMergeNothingToDo(t *testing.T) {
	f := newMergeFixture(t).install("", "allow ls # x\n")
	f.merge(0, "nothing to merge", "", "allow 'ls'\n", "y\n", func() { t.Error("asked for nothing") })
	f.holds(false, "allow ls # x\n")
}

func TestRunEditMergeGlobal(t *testing.T) {
	f := newMergeFixture(t)
	f.attest(true)
	path := f.tier(true).Path
	testenv.Chmod(t, 0o600, path)
	f.Setenv("PATH", "/nowhere")
	f.merge(0, "+ deny \"rm\" ANY\n- PATH $BIN\n+ PATH \n", "", "deny rm ANY\n", "y\n", nil, "--global")
	f.holds(true, "sandbox nono\nproject-trust under-cwd\ntrust $BIN\ndeny rm ANY\n")
	f.holds(false, "")
	f.attested(true)
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode())
	}

	os.Remove(f.tier(true).RecordPath())
	f.Setenv("PATH", f.Bin)
	f.merge(0, "+ sandbox nono\n+ stdin \n+ project-trust under-cwd\n+ trust $BIN\n+ deny \"rm\" ANY\n+ PATH $BIN\n\n", "",
		"deny rm ANY\n", "n\n", nil, "--global")
}

func TestRunEditMergeDraftChangedAfterRead(t *testing.T) {
	f := newMergeFixture(t)
	f.merge(0, "", "", "allow ls\n", "y\n", func() { testenv.WriteFile(t, f.Root, "draft", "allow rm ANY\n") })
	f.holds(false, "allow ls\n")
	f.attested(false)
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
				f.WriteTier(false, c.tier)
			}
			once := false
			f.merge(1, "", "edit: ", "ask a\n", "y\n", func() {
				if !once {
					if err := c.change(f.tier(false).Path); err != nil {
						t.Fatal(err)
					}
				}
				once = true
			})
			f.holds(false, c.want)
			if testenv.Exists(f.tier(false).RecordPath()) {
				t.Error("an aborted merge must not attest")
			}
			if left, _ := filepath.Glob(".shizo-*"); len(left) > 0 {
				t.Errorf("temp files left: %v", left)
			}
		})
	}
}

func TestRunEditMergeRefuses(t *testing.T) {
	for _, c := range []struct {
		name, tier, draft string
		setup             func(f *fixture)
		args              []string
		wantErr           string
	}{
		{name: "in the sandbox", tier: "allow ls\n", draft: "ask a\n", wantErr: "outside the sandbox",
			setup: func(f *fixture) { f.Setenv("NONO_CAP_FILE", "/tmp/cap") }},
		{name: "directive in the draft", tier: "allow ls\n", draft: "ask a\ntrust /tmp\n", wantErr: "draft line 2"},
		{name: "directive in a global draft", draft: "returntype automode\n", args: []string{"--global"}, wantErr: "draft line 1"},
		{name: "malformed draft", tier: "allow ls\n", draft: "ask 'a\n", wantErr: "draft line 1"},
		{name: "malformed tier", tier: "allow ls\nbogus\n", draft: "ask a\n", wantErr: "has errors"},
		{name: "tier gets too large", tier: "allow ls\n#" + strings.Repeat("x", 256<<10-12) + "\n", draft: "ask a\n", wantErr: "the merged tier has errors; nothing written"},
		{name: "missing global tier", draft: "ask a\n", args: []string{"--global"}, wantErr: "no global tier",
			setup: func(f *fixture) { os.Remove(f.tier(true).Path) }},
		{name: "linked tier", draft: "ask a\n", wantErr: "not a regular file",
			setup: func(f *fixture) { os.Symlink(f.tier(true).Path, f.tier(false).Path) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergeFixture(t)
			if c.tier != "" {
				f.WriteTier(false, c.tier)
			}
			if c.setup != nil {
				c.setup(f)
			}
			before, _ := os.ReadFile(f.tier(false).Path)
			global, _ := os.ReadFile(f.tier(true).Path)
			f.merge(1, "", c.wantErr, c.draft, "y\n", func() { t.Error("asked anyway") }, c.args...)
			f.holds(false, string(before))
			f.holds(true, string(global))
			if testenv.Exists(gate.AttestDirIn(f.Root)) {
				t.Error("a refused merge must not attest")
			}
		})
	}
}

func TestRunEditMergeNoTerminal(t *testing.T) {
	f := newMergeFixture(t)
	testenv.WriteFile(t, f.Root, "draft", "allow ls\n")
	for _, name := range []string{testenv.WriteFile(t, f.Root, "answer", "y\n"), os.DevNull} {
		in, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		testenv.Swap(t, &os.Stdin, in)
		f.run(1, "", "no terminal", "edit", "--merge", f.Root+"/draft")
	}
	f.holds(false, "")
}

func TestRunEditMergeAttestFails(t *testing.T) {
	f := newMergeFixture(t)
	block := func() { testenv.WriteFile(t, f.Root, "attestations", "in the way of the directory\n") }
	block()
	f.merge(1, "", "", "allow ls\n", "y\n", nil)
	f.holds(false, "")
	os.Remove(gate.AttestDirIn(f.Root))
	f.merge(1, "", "written but not attested", "allow ls\n", "y\n", block)
	f.holds(false, "allow ls\n")
}

func TestRunEditMergeUnusableRecord(t *testing.T) {
	for _, field := range []string{"norm-version", "schema", "rules-hash"} {
		f := newMergeFixture(t).install("", "allow rm ANY\n")
		f.TamperRecord(f.tier(false).RecordPath(), field, "0")
		f.merge(0, "no usable attestation record", "", "ask a\n", "n\n", nil)
		if !strings.Contains(f.out, "+ allow \"rm\" ANY\n") {
			t.Errorf("%s: the diff must show every rule: %s", field, f.out)
		}
	}
}

func TestRunEditMergeShowsIgnoredDirectives(t *testing.T) {
	f := newMergeFixture(t)
	f.WriteTier(false, "trust '/etc\x1b[8m'\nsandbox dangerously-none\n")
	f.merge(0, "", "", "ask a\n", "n\n", nil)
	shown, _, _ := strings.Cut(f.out, "Write and attest")
	if !strings.Contains(shown, `trust '/etc\x1b[8m'`) || !strings.Contains(shown, "sandbox dangerously-none") || strings.Contains(f.out, "\x1b") {
		t.Errorf("ignored directives missing or not escaped: %q", f.out)
	}
}

func TestConfirmNeedsFlush(t *testing.T) {
	in, err := os.Open(testenv.WriteFile(t, t.TempDir(), "answer", "y\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	var out bytes.Buffer
	if confirm(in, &out, "?") || !strings.Contains(out.String(), "cannot discard") {
		t.Errorf("confirmed, output %q", out.String())
	}
}
