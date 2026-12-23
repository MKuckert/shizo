package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addFixture is one `shizo add` run in a scratch project with a few commands.
type addFixture struct {
	bin, proj, tier string
	out, errb       bytes.Buffer
}

func newAddFixture(t *testing.T, global, project string) *addFixture {
	t.Helper()
	root := t.TempDir()
	f := &addFixture{bin: t.TempDir(), proj: t.TempDir()}
	f.tier = filepath.Join(f.proj, ".shizo")
	t.Chdir(f.proj)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("PATH", f.bin)
	for _, name := range []string{"git", "pnpm", "tee"} {
		mkExe(t, f.bin, name)
	}
	mkExe(t, f.proj, "tool")
	body := "sandbox nono\nproject-trust under-cwd\ntrust " + f.bin + "\n" + global
	writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)
	if project != "" {
		writeFile(t, f.proj, ".shizo", project)
	}
	return f
}

// scriptedTerminal hands out one chunk of input per read, like a terminal.
type scriptedTerminal struct {
	chunks []string
	end    error
}

func (s *scriptedTerminal) Read(p []byte) (int, error) {
	if len(s.chunks) == 0 {
		return 0, s.end
	}
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}

// run answers with one chunk per question; the input ends with err after them.
func (f *addFixture) run(t *testing.T, end error, args []string, input ...string) int {
	t.Helper()
	old := confirmTerminal
	defer func() { confirmTerminal = old }()
	in := &scriptedTerminal{input, end}
	confirmTerminal = func(io.Writer) (io.Reader, bool) { return in, true }
	f.out.Reset()
	f.errb.Reset()
	return runAdd(args, &f.out, &f.errb)
}

const (
	enter = "\r"
	down  = "\x1b[B"
)

func TestRunAdd(t *testing.T) {
	for _, c := range []struct {
		name, global, project string
		args                  []string
		input                 []string
		rc                    int
		want                  string   // the tier afterwards
		shows                 []string // in stdout or stderr; $BIN and $PROJ are replaced
	}{
		{"every question", "", "", []string{"pnpm exec test | tee out"},
			[]string{enter, enter, enter, down + enter, "y\n"}, 0, "allow pnpm exec ANY\n",
			[]string{"Add a rule for which command?\r\n  > ask   pnpm exec test\r\n    ask   tee out\r\n",
				"What should the rule do?", "Match how?", "Match which prefix?\r\n  > pnpm exec test ANY\r\n    pnpm exec ANY\r\n    pnpm ANY   (any use of pnpm)\r\n",
				"\nrule: allow pnpm exec ANY\n\nbefore:\ndecision: ask\nreason:   no rule matches: pnpm exec test; no rule matches: tee out\ncommands:\n",
				"\nafter:\ndecision: ask\nreason:   no rule matches: tee out\ncommands:\n  allow pnpm exec test  ($BIN/pnpm)  [allow pnpm exec ANY]\n  ask   tee out  ($BIN/tee)\n",
				"+ allow \"pnpm\" \"exec\" ANY\n", "Write and attest this tier? [y/N]"}},
		{"HAS", "", "", []string{"git push -rf --to=x"},
			[]string{"j\r", "j\r", down + down + down + enter, enter, "y\n"}, 0, "ask git push -rf HAS --to\n",
			[]string{"Which flag?\r\n  > -rf\r\n    -r\r\n    -f\r\n    --to   (any value)\r\n    --to=x\r\n"}},
		{"flags skip questions", "", "", []string{"--deny", "git push -f", "--exact"},
			[]string{"y\n"}, 0, "deny git push -f\n", nil},
		{"no question for one segment", "", "", []string{"--allow", "--any", "git status"},
			[]string{enter, "y\n"}, 0, "allow git status ANY\n", nil},
		{"covered options are left out", "allow git push ANY\nallow git ANY fetch\n", "", []string{"--allow", "git push"},
			[]string{enter, enter, "y\n"}, 0, "allow git ANY\n",
			[]string{"Match how?\r\n  > ANY    a prefix, then anything\r\nMatch", "prefix?\r\n  > git ANY   (any use of git)\r\n"}},
		{"a covered verb is left out", "allow git ANY\n", "", []string{"git push"},
			[]string{enter, down + enter, "y\n"}, 0, "ask git push\n",
			[]string{"do?\r\n  > ask    always ask first\r\n    deny   never run it\r\n"}},
		{"replacement", "", "# why\ndeny git push ANY reason \"no\"\n", []string{"--allow", "--any", "git push"},
			[]string{enter, "y\n"}, 0, "# why\nallow git push ANY\n",
			[]string{"  > git push ANY   (replaces: deny git push ANY)\r\n", "note: replaces: deny git push ANY\n"}},
		{"exact replacement, no menu", "", "ask git push\n", []string{"--allow", "--exact", "git push"},
			[]string{"y\n"}, 0, "allow git push\n", []string{"note: replaces: ask git push\n"}},
		{"path inside the project", "", "trust .\n", []string{"--allow", "--exact", "./tool"},
			[]string{"y\n"}, 0, "trust .\nallow $PROJ/tool\n",
			[]string{"note: the command is inside this project, so the rule won't match in a checkout elsewhere\n"}},
		{"stdin directive", "stdin ask\n", "", []string{"--any", "git log | tee out"},
			[]string{down + enter, enter, enter, "y\n"}, 0, "allow tee out ANY\n",
			[]string{"note: this command reads stdin, so it is still asked because of the global `stdin ask`\n",
				"stdin-fed command downgraded by stdin directive: tee out"}},
		{"unselectable segments are skipped", "", "", []string{"--allow", "--exact", "cd x && sudo a && git status"},
			[]string{enter, "y\n"}, 0, "allow git status\n",
			[]string{"command?\r\n    allow cd x   (safe builtin, always allowed without a rule)\r\n" +
				"    deny  sudo a   (command 'sudo' is unconditionally denied)\r\n  > ask   git status\r\n"}},
		{"substitution needs ANY", "", "", []string{"--allow", "git log $(git status)"},
			[]string{enter, enter, enter, "y\n"}, 0, "allow git log ANY\n",
			[]string{"  > ask   git log <subst>\r\n    ask   git status\r\n", "Match how?\r\n  > ANY    a prefix, then anything\r\nMatch"}},
		{"hidden characters are spelled out", "", "", []string{"--allow", "git \x1b[2J"},
			[]string{enter, enter, "y\n"}, 0, "allow git ANY\n",
			[]string{"no rule matches: git \\x1b[2J\n", "  ask   git \\x1b[2J  ("}},

		{"declined", "", "", []string{"--allow", "--exact", "git status"}, []string{"\n"}, 0, "", []string{"nothing written"}},
		{"extra Enters do not confirm", "", "", []string{"--allow", "--any", "git status"},
			[]string{enter + enter + enter, "\n"}, 0, "", []string{"declined — nothing written"}},
		{"Esc", "", "", []string{"git status"}, []string{"\x1b"}, 0, "", []string{"cancelled — nothing written\n"}},
		{"Ctrl-C in a later menu", "", "", []string{"git status"}, []string{enter, "\x03"}, 0, "", []string{"cancelled — nothing written\n"}},
		{"end of input", "", "", []string{"git status"}, nil, 0, "", []string{"cancelled — nothing written\n"}},

		{"unresolvable word", "", "", []string{"git $X"}, nil, 1, "", []string{"add: no rule can change this:\n  git <var>: unresolvable word"}},
		{"heredoc", "", "", []string{"git a <<E\nx\nE"}, nil, 1, "", []string{"here-documents"}},
		{"assignment", "", "", []string{"X=1"}, nil, 1, "", []string{"<assignment>: assignment prefix"}},
		{"redirect outside", "", "", []string{"git a > /etc/x"}, nil, 1, "", []string{"no rule can change this: write redirect escapes"}},
		{"redirect outside behind a denied command", "", "", []string{"--allow", "--exact", "sudo a; git status > /etc/x"}, []string{enter, "y\n"}, 1, "", []string{"no rule can change this: write redirect escapes the allowed directories: /etc/x"}},
		{"redirect after cd behind a denied command", "", "", []string{"--allow", "--exact", "cd x; nope; git status > y"}, []string{enter, "y\n"}, 1, "", []string{"no rule can change this: write redirect denied because 'cd'"}},
		{"expansion outside argv behind a denied command", "", "", []string{"--allow", "--exact", "sudo a; [[ $X ]] && git status"}, []string{enter, "y\n"}, 1, "", []string{"no rule can change this: parameter or arithmetic expansion"}},
		{"expansion in one segment only", "", "", []string{"--allow", "--exact", "git $X; git status > y"}, []string{enter, "y\n"}, 0, "allow git status\n", []string{"    deny  git <var>   (unresolvable word"}},
		{"unconditionally denied", "", "", []string{"sudo git"}, nil, 1, "", []string{"unconditionally denied"}},
		{"safe builtin", "", "", []string{"echo hi"}, nil, 1, "", []string{"echo hi: safe builtin"}},
		{"not found", "", "", []string{"nope"}, nil, 1, "", []string{"command not found in PATH: nope"}},
		{"untrusted", "", "", []string{"/usr/bin/env0 || ./tool"}, nil, 1, "", []string{"  ./tool: command resolves outside trusted directories: $PROJ/tool\n"}},
		{"parse error", "", "", []string{"git 'a"}, nil, 1, "", []string{"parse error"}},
		{"only a comment", "", "", []string{"# hi"}, nil, 1, "", []string{"no command here"}},

		{"no option left", "deny git ANY\n", "", []string{"git push"}, nil, 1, "",
			[]string{"add: no such rule would change anything, because of:\n  global: deny git ANY\n"}},
		{"covered by the project", "", "allow git ANY\n", []string{"--allow", "--exact", "git push"}, nil, 1, "allow git ANY\n",
			[]string{"  project: allow git ANY\n"}},
		{"most arguments", "", "", []string{"--deny", "--exact", "git" + strings.Repeat(" -f", 100)}, []string{"y\n"}, 0, "deny git" + strings.Repeat(" -f", 100) + "\n", nil},
		{"too many arguments", "", "", []string{"--deny", "--exact", "git" + strings.Repeat(" -f", 101)}, []string{"y\n"}, 1, "", []string{"add: the command has more than 100 arguments; write its rule with 'shizo edit'"}},
		{"no flag for HAS", "", "", []string{"--deny", "--has", "git push"}, nil, 1, "", []string{"no flag for --has"}},
		{"exact with a substitution", "", "", []string{"--exact", "--deny", "git $(git a)"}, []string{enter}, 1, "", []string{"a rule cannot hold one of the words"}},
		{"malformed project tier", "", "allow\n", []string{"git push"}, nil, 1, "allow\n", []string{"add: project tier: rule needs"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newAddFixture(t, c.global, c.project)
			subst := strings.NewReplacer("$BIN", f.bin, "$PROJ", f.proj)
			rc := f.run(t, io.EOF, c.args, c.input...)
			if rc != c.rc {
				t.Errorf("rc=%d, want %d", rc, c.rc)
			}
			wantFile(t, f.tier, subst.Replace(c.want))
			all := f.out.String() + f.errb.String()
			for _, s := range c.shows {
				if !strings.Contains(all, subst.Replace(s)) {
					t.Errorf("does not show %q", subst.Replace(s))
				}
			}
			if t.Failed() {
				t.Logf("output:\n%s", all)
			}
		})
	}
}

func TestRunAddUsage(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "exactly one command"},
		{[]string{"git", "push"}, "exactly one command"},
		{[]string{"--allow"}, "exactly one command"},
		{[]string{" "}, "no command given"},
		{[]string{"--global", "git push"}, `unknown flag "--global"`},
		{[]string{"--yes", "git push"}, `unknown flag "--yes"`},
		{[]string{"--allow", "--deny", "git push"}, "--deny: only one flag of its kind"},
		{[]string{"--any", "git push", "--exact"}, "--exact: only one flag of its kind"},
		{[]string{"--allow", "--has", "git push -f"}, "--allow --has"},
		{[]string{"--has", "git push -f", "--allow"}, "--allow --has"},
	} {
		f := newAddFixture(t, "", "")
		if rc := f.run(t, io.EOF, c.args); rc != 2 || !strings.Contains(f.errb.String(), c.want) || !strings.Contains(f.errb.String(), "usage: shizo add") {
			t.Errorf("%q: rc=%d err=%q", c.args, rc, f.errb.String())
		}
	}
	f := newAddFixture(t, "", "")
	if rc := f.run(t, io.EOF, []string{"--help"}); rc != 0 || !strings.Contains(f.out.String(), "usage: shizo add") {
		t.Errorf("--help: rc=%d out=%q", rc, f.out.String())
	}
}

func TestRunAddRefuses(t *testing.T) {
	yes := []string{enter, "y\n"}
	args := []string{"--allow", "--any", "git push"}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, f *addFixture)
		end   error
		input []string
		rc    int
		want  string
	}{
		{"inside the sandbox", func(t *testing.T, _ *addFixture) { t.Setenv("NONO_CAP_FILE", "/x") }, io.EOF, yes, 1, "outside the sandbox"},
		{"no global tier", func(t *testing.T, _ *addFixture) { t.Setenv("SHIZO_DIR", t.TempDir()) }, io.EOF, yes, 1, "add: global tier: open"},
		{"malformed global tier", func(t *testing.T, _ *addFixture) {
			writeFile(t, os.Getenv("SHIZO_DIR"), "global/rules", "sandbox nono\nbogus\n")
		}, io.EOF, yes, 1, "add: global tier: unknown directive: bogus"},
		{"project tier is a symlink", func(t *testing.T, f *addFixture) {
			if err := os.Symlink("elsewhere", f.tier); err != nil {
				t.Fatal(err)
			}
		}, io.EOF, yes, 1, "not a regular file"},
		{"read error", func(*testing.T, *addFixture) {}, errors.New("terminal gone"), nil, 1, "add: terminal gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newAddFixture(t, "", "")
			c.setup(t, f)
			if rc := f.run(t, c.end, args, c.input...); rc != c.rc || !strings.Contains(f.errb.String(), c.want) {
				t.Errorf("rc=%d err=%q", rc, f.errb.String())
			}
			wantFile(t, f.tier, "")
		})
	}
}

// As root, the hook denies everything under sandbox nono.
func TestRunAddWarnsRoot(t *testing.T) {
	f := newAddFixture(t, "", "")
	old := euidFn
	defer func() { euidFn = old }()
	euidFn = func() int { return 0 }
	f.run(t, io.EOF, []string{"--allow", "--exact", "git push"}, "\n")
	if !strings.Contains(f.errb.String(), "every command stays denied until this is fixed: sandbox nono requires a non-root user") {
		t.Errorf("err=%q", f.errb.String())
	}
}

// The real confirmTerminal: neither a file nor /dev/null is a terminal.
func TestRunAddNoTerminal(t *testing.T) {
	f := newAddFixture(t, "", "")
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()
	for _, name := range []string{writeFile(t, t.TempDir(), "in", "\r\ry\n"), os.DevNull} {
		in, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin = in
		f.errb.Reset()
		rc := runAdd([]string{"--allow", "--exact", "git push"}, &f.out, &f.errb)
		in.Close()
		if rc != 2 || !strings.Contains(f.errb.String(), "needs a terminal") {
			t.Errorf("stdin %s: rc=%d err=%q", name, rc, f.errb.String())
		}
	}
	wantFile(t, f.tier, "")
}

// Earlier unattested project edits are used without a warning, since the diff
// shows them; an unattested global tier denies everything and says so.
func TestRunAddUnattested(t *testing.T) {
	for _, c := range []struct {
		name, global string
		warn         bool
	}{
		{"changed since attested", "sandbox nono\ntrust $BIN\nallow git log\n", true},
		{"dangerously-none needs no record", "sandbox dangerously-none\ntrust $BIN\n", false},
	} {
		f := newAddFixture(t, "", "deny git log\n")
		writeFile(t, os.Getenv("SHIZO_DIR"), "global/rules", strings.ReplaceAll(c.global, "$BIN", f.bin))
		if rc := f.run(t, io.EOF, []string{"--allow", "--exact", "git push"}, "y\n"); rc != 0 {
			t.Errorf("%s: rc=%d err=%q", c.name, rc, f.errb.String())
		}
		if got := strings.Contains(f.errb.String(), "every command stays denied"); got != c.warn {
			t.Errorf("%s: warning %v, want %v: %q", c.name, got, c.warn, f.errb.String())
		}
		if !strings.Contains(f.out.String(), "+ deny \"git\" \"log\"\n") {
			t.Errorf("%s: the diff lacks the earlier edit:\n%s", c.name, f.out.String())
		}
		wantFile(t, f.tier, "deny git log\nallow git push\n")
	}
}
