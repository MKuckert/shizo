package main

import (
	"os"
	"path/filepath"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

func (f *fixture) editor(body string) string {
	f.Helper()
	testenv.WriteExe(f.T, f.Root, "editor.sh")
	return testenv.WriteFile(f.T, f.Root, "editor.sh", "#!/bin/sh\n"+body+"\n")
}

func TestRunEdit(t *testing.T) {
	const tier = "deny git push ANY\n"
	for _, c := range []struct {
		name, editor, flag string
		rc                 int
		out, err           string
		attested           bool
	}{
		{name: "changes the tier", editor: `echo 'allow ls ANY' >> "$1"`, out: "attested project tier", attested: true},
		{name: "with a flag", editor: `[ $# = 2 ] && [ "$1" = --flag ] && [ "$2" = "$PROJ/.shizo" ]`, flag: " --flag",
			out: "attested project tier", attested: true},
		{name: "cancelled", editor: "exit 3", out: "attestation skipped"},
		{name: "deletes the tier", editor: `/bin/rm -f "$1"`, rc: 1, err: "unreadable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.WriteTier(false, tier)
			f.Setenv("EDITOR", f.editor(f.Expand(c.editor))+c.flag)
			f.run(c.rc, c.out, c.err, "edit")
			if testenv.Exists(f.tier(false).RecordPath()) != c.attested {
				t.Errorf("attested = %v, want %v", !c.attested, c.attested)
			}
			if c.attested {
				f.install("sandbox nono\n", "").loads()
			}
		})
	}
}

func TestRunEditGlobal(t *testing.T) {
	f := newFixture(t)
	f.WriteTier(true, "sandbox nono\ntrust $BIN\nallow git status ANY\n")
	f.Setenv("VISUAL", f.editor("exit 0"))
	f.run(0, "attested global tier", "", "edit", "--global")
	f.loads()
	if got := f.record(true).Fields; got["normalized-path"] != f.Bin || got["tier"] != "global" {
		t.Errorf("record = %q", got)
	}
}

func TestRunEditRefuses(t *testing.T) {
	f := newFixture(t)
	f.WriteTier(false, "deny git push ANY\n")
	for _, editor := range []string{"", "   "} {
		f.Setenv("EDITOR", editor)
		f.run(1, "", "neither $EDITOR nor $VISUAL", "edit")
	}
	f.Setenv("EDITOR", filepath.Join(f.Root, "no-such-editor"))
	f.run(1, "", "edit:", "edit")
	f.Setenv("EDITOR", f.editor(`: > "`+f.Root+`/editor-ran"`))
	f.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	f.run(1, "", "must be run outside the sandbox", "edit", "--global")
	if testenv.Exists(filepath.Join(f.Root, "editor-ran")) {
		t.Error("editor must not run inside the sandbox")
	}
	if _, err := os.Stat(gate.AttestDirIn(f.Root)); !os.IsNotExist(err) {
		t.Error("a refused edit must not write a record")
	}
}

func TestRunEditArgErrors(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		rc       int
		out, err string
		args     []string
	}{
		{2, "", "unknown flag", []string{"--bogus"}},
		{2, "", "too many arguments", []string{"FILE"}},
		{2, "", "too many arguments", []string{"--global", "FILE"}},
		{2, "", "needs one FILE", []string{"--merge"}},
		{2, "", "needs one FILE", []string{"--merge", ""}},
		{2, "", "needs one FILE", []string{"--merge", "--global"}},
		{2, "", "needs one FILE", []string{"--merge", "a", "--merge", "b"}},
		{2, "", "too many arguments", []string{"--merge", "a", "b"}},
		{1, "", "draft unreadable", []string{"--merge", "/no/such/draft"}},
		{0, "usage: shizo edit", "", []string{"-h"}},
	} {
		f.run(c.rc, c.out, c.err, append([]string{"edit"}, c.args...)...)
	}
}
