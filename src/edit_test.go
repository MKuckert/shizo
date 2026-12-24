package main

import (
	"os"
	"path/filepath"
	"testing"
)

// editor writes a script and returns its path.
func (f *fixture) editor(body string) string {
	f.Helper()
	mkExe(f.T, f.root, "editor.sh")
	return writeFile(f.T, f.root, "editor.sh", "#!/bin/sh\n"+body+"\n")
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
			f.write(false, tier)
			f.Setenv("EDITOR", f.editor(f.expand(c.editor))+c.flag)
			f.run(c.rc, c.out, c.err, "edit")
			if exists(f.tier(false).recordPath()) != c.attested {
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
	f.write(true, "sandbox nono\ntrust $BIN\nallow git status ANY\n")
	f.Setenv("VISUAL", f.editor("exit 0"))
	f.run(0, "attested global tier", "", "edit", "--global")
	f.loads()
	if got := f.record(true).fields; got["normalized-path"] != f.bin || got["tier"] != "global" {
		t.Errorf("record = %q", got)
	}
}

func TestRunEditRefuses(t *testing.T) {
	f := newFixture(t)
	f.write(false, "deny git push ANY\n")
	for _, editor := range []string{"", "   "} {
		f.Setenv("EDITOR", editor)
		f.run(1, "", "neither $EDITOR nor $VISUAL", "edit")
	}
	f.Setenv("EDITOR", filepath.Join(f.root, "no-such-editor"))
	f.run(1, "", "edit:", "edit")
	f.Setenv("EDITOR", f.editor(`: > "`+f.root+`/editor-ran"`))
	f.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	f.run(1, "", "must be run outside the sandbox", "edit", "--global")
	if exists(filepath.Join(f.root, "editor-ran")) {
		t.Error("editor must not run inside the sandbox")
	}
	if _, err := os.Stat(attestDirIn(f.root)); !os.IsNotExist(err) {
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
