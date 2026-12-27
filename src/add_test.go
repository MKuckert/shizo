package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func newAdd(t *testing.T, global, project string) *fixture {
	t.Helper()
	f := newFixture(t).install("sandbox nono\nproject-trust under-cwd\ntrust $BIN\n"+global, "")
	f.Exe("git", "pnpm", "tee")
	testenv.WriteExe(t, f.Proj, "tool")
	if project != "" {
		f.WriteTier(false, project)
	}
	return f
}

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

func (f *fixture) add(rc int, err string, end error, args []string, input ...string) {
	f.Helper()
	in := &scriptedTerminal{input, end}
	testenv.Swap(f.T, &confirmTerminal, func(io.Writer) (io.Reader, bool) { return in, true })
	f.run(rc, "", err, append([]string{"add"}, args...)...)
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
		want                  string
		shows                 []string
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
		{"global override", "deny git ANY\n", "", []string{"--allow", "--exact", "git push"},
			[]string{"y\n"}, 0, "allow git push\n",
			[]string{"note: overrides global: deny git ANY\n", "after:\ndecision: allow\n",
				"+ allow \"git\" \"push\"\n+ overrides deny \"git\" ANY\n", ".attest\noverrides global: deny git ANY\n"}},
		{"path inside the project", "", "trust .\n", []string{"--allow", "--exact", "./tool"},
			[]string{"y\n"}, 0, "trust .\nallow $PROJ/tool\n",
			[]string{"note: the command is inside this project, so the rule won't match in a checkout elsewhere\n"}},
		{"stdin directive", "stdin ask\n", "", []string{"--any", "git log | tee out"},
			[]string{down + enter, enter, enter, "y\n"}, 0, "allow tee out ANY\n",
			[]string{"note: this command reads stdin, so it is still asked because of the global `stdin ask`\n",
				"stdin-fed command downgraded by stdin directive: tee out"}},
		{"default deny", "", "default deny\n", []string{"--allow", "--exact", "git log | tee out"},
			[]string{enter, "y\n"}, 0, "default deny\nallow git log\n",
			[]string{"  > deny  git log\r\n    deny  tee out\r\n",
				"before:\ndecision: deny\nreason:   no rule matches: git log — this project denies unmatched commands; ",
				"after:\ndecision: deny\nreason:   no rule matches: tee out — this project denies unmatched commands; "}},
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

		{"no option left", "deny git ANY\n", "", []string{"--deny", "git push"}, nil, 1, "",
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
			f := newAdd(t, c.global, c.project)
			f.add(c.rc, "", io.EOF, c.args, c.input...)
			f.holds(false, c.want)
			for _, s := range c.shows {
				if !strings.Contains(f.out+f.err, f.Expand(s)) {
					t.Errorf("does not show %q", f.Expand(s))
				}
			}
			if t.Failed() {
				t.Logf("output:\n%s", f.out+f.err)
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
		f := newAdd(t, "", "")
		f.add(2, c.want, io.EOF, c.args)
		if !strings.Contains(f.err, "usage: shizo add") {
			t.Errorf("%q: no usage: %s", c.args, f.err)
		}
	}
	newAdd(t, "", "").run(0, "usage: shizo add", "", "add", "--help")
}

func TestRunAddRefuses(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *fixture)
		end   error
		input []string
		want  string
	}{
		{"inside the sandbox", func(f *fixture) { f.Setenv("NONO_CAP_FILE", "/x") }, io.EOF, []string{enter, "y\n"}, "outside the sandbox"},
		{"no global tier", func(f *fixture) { f.Setenv("SHIZO_DIR", f.TempDir()) }, io.EOF, []string{enter, "y\n"}, "add: global tier: open"},
		{"malformed global tier", func(f *fixture) { f.WriteTier(true, "sandbox nono\nbogus\n") }, io.EOF, []string{enter, "y\n"},
			"add: global tier: unknown directive: bogus"},
		{"project tier is a symlink", func(f *fixture) {
			if err := os.Symlink("elsewhere", f.Proj+"/.shizo"); err != nil {
				f.Fatal(err)
			}
		}, io.EOF, []string{enter, "y\n"}, "not a regular file"},
		{"read error", func(*fixture) {}, errors.New("terminal gone"), nil, "add: terminal gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newAdd(t, "", "")
			c.setup(f)
			f.add(1, c.want, c.end, []string{"--allow", "--any", "git push"}, c.input...)
			f.holds(false, "")
		})
	}
}

func TestRunAddInRootDirectory(t *testing.T) {
	f := newAdd(t, "", "")
	t.Chdir("/")
	f.add(0, "", io.EOF, []string{"--allow", "--exact", f.Bin + "/git push"}, "n\n")
	if !strings.Contains(f.out, "note: the command is inside this project") {
		t.Errorf("no note: %s", f.out)
	}
}

func TestRunAddWarnsUnusableGlobal(t *testing.T) {
	f := newAdd(t, "", "")
	f.TamperRecord(f.tier(true).RecordPath(), "rules-hash", "x")
	f.add(0, "every command stays denied until this is fixed: global rules changed since attestation", io.EOF,
		[]string{"--allow", "--exact", "git push"}, "\n")
}

func TestRunAddNoTerminal(t *testing.T) {
	f := newAdd(t, "", "")
	for _, name := range []string{testenv.WriteFile(t, t.TempDir(), "in", "\r\ry\n"), os.DevNull} {
		in, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		testenv.Swap(t, &os.Stdin, in)
		f.run(2, "", "needs a terminal", "add", "--allow", "--exact", "git push")
	}
	f.holds(false, "")
}

func TestRunAddUnattested(t *testing.T) {
	for global, warn := range map[string]bool{
		"sandbox nono\ntrust $BIN\nallow git log\n": true,
		"sandbox dangerously-none\ntrust $BIN\n":    false,
	} {
		f := newAdd(t, "", "deny git log\n")
		f.WriteTier(true, global)
		f.add(0, "", io.EOF, []string{"--allow", "--exact", "git push"}, "y\n")
		if got := strings.Contains(f.err, "every command stays denied"); got != warn {
			t.Errorf("%s: warning %v, want %v: %q", global, got, warn, f.err)
		}
		if !strings.Contains(f.out, "+ deny \"git\" \"log\"\n") {
			t.Errorf("%s: the diff lacks the earlier edit:\n%s", global, f.out)
		}
		f.holds(false, "deny git log\nallow git push\n")
	}
}
