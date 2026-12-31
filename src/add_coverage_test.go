package main

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

func TestAssess(t *testing.T) {
	const hidden = "hidden by "
	for _, c := range []struct {
		name, global, project, opt string
		want                       string
	}{
		{"nothing on file", "", "", "allow git push ANY", ""},
		{"same rule", "", "allow git push ANY", "allow git push ANY", hidden + "project: allow git push ANY"},
		{"broader allow", "allow git ANY", "", "allow git push ANY", hidden + "global: allow git ANY"},
		{"broader ask covers allow and ask", "", "ask git ANY", "allow git push", hidden + "project: ask git ANY"},
		{"broader ask covers ask", "", "ask git ANY", "ask git push", hidden + "project: ask git ANY"},
		{"broader ask does not cover deny", "", "ask git ANY", "deny git push", ""},
		{"broader allow does not cover ask", "allow git ANY", "", "ask git push", ""},
		{"broader deny covers deny", "deny git ANY", "", "deny git push ANY", hidden + "global: deny git ANY"},
		{"a deny is named before an allow", "allow git ANY\ndeny git push ANY", "", "allow git push ANY", hidden + "global: deny git push ANY"},
		{"narrower deny", "", "deny pnpm exec build ANY", "allow pnpm exec ANY", "still denied: pnpm exec build ANY"},
		{"narrower ask", "ask git push ANY", "", "allow git ANY", "still asked: git push ANY"},
		{"stricter rules only", "ask git push ANY\nallow git log", "", "ask git ANY", ""},
		{"exact deny against a prefix", "deny git push", "", "allow git push ANY", "still denied: git push"},
		{"exact deny against exact", "deny git push", "", "allow git push", hidden + "global: deny git push"},
		{"other command", "deny npm ANY", "", "allow git ANY", ""},
		{"other command, exact", "deny npm\nask npm push", "", "allow git ANY", ""},
		{"other command, exact, HAS", "deny rm -f", "", "ask git HAS -f", ""},
		{"other path, exact", "deny /opt/git push", "", "allow /bin/git ANY", ""},
		{"path of a bare name, exact", "deny /bin/git push", "", "allow git ANY", "still denied: /bin/git push"},
		{"bare name of a path, exact", "deny git push", "", "allow /bin/git ANY", "still denied: git push"},
		{"quoted keyword is no ANY", "deny git 'ANY'", "", "allow git push", ""},

		{"HAS deny, flag in the option", "deny git HAS -f", "", "allow git push -f ANY", hidden + "global: deny git HAS -f"},
		{"HAS deny, flag in a bundle", "deny rm HAS -f", "", "allow rm -rf x", hidden + "global: deny rm HAS -f"},
		{"HAS deny, flag may follow", "deny git HAS -f", "", "allow git push ANY", "still denied: git HAS -f"},
		{"HAS deny, exact option without it", "deny git HAS -f", "", "allow git push", ""},
		{"HAS deny, flag before its prefix ends", "deny git push HAS -f", "", "allow git -f push ANY", ""},
		{"HAS by HAS", "deny git HAS --x", "", "ask git push HAS --x=1", hidden + "global: deny git HAS --x"},
		{"HAS bundle by its letter", "deny rm HAS -f", "", "ask rm HAS -rf", hidden + "global: deny rm HAS -f"},
		{"HAS letter by a bundle", "deny rm HAS -rf", "", "ask rm HAS -f", "still denied: rm HAS -rf"},
		{"HAS any value by one value", "deny git HAS --x=1", "", "ask git HAS --x", "still denied: git HAS --x=1"},
		{"HAS value by any value", "deny git HAS --x=", "", "ask git HAS --x=1", hidden + "global: deny git HAS --x="},
		{"HAS by a prefix that is the flag", "deny git -f ANY", "", "ask git HAS -f", "still denied: git -f ANY"},
		{"HAS by ANY", "deny git ANY", "", "ask git HAS -f", hidden + "global: deny git ANY"},

		{"ANY in the middle, exact option", "deny git ANY --force", "", "allow git push --force", hidden + "global: deny git ANY --force"},
		{"ANY in the middle, open option", "deny git ANY --force", "", "allow git push --force ANY", "still denied: git ANY --force"},
		{"ANY first", "deny ANY", "", "allow git push ANY", hidden + "global: deny ANY"},
		{"ANY first, last word", "deny ANY push", "", "allow git push", hidden + "global: deny ANY push"},
		{"ANY first meets the command as typed", "deny ANY git", "", "allow git", "still denied: ANY git"},

		{"STDIN rule never covers", "deny STDIN git ANY", "", "allow git push", "still denied: STDIN git ANY"},
		{"path rule does not cover a bare name", "deny /bin/git ANY", "", "allow git push", "still denied: /bin/git ANY"},
		{"bare rule covers a path", "deny git ANY", "", "allow /bin/git push", hidden + "global: deny git ANY"},
		{"same path", "deny /bin/git ANY", "", "allow /bin/git push", hidden + "global: deny /bin/git ANY"},
		{"another path", "deny /opt/git ANY", "", "allow /bin/git push", ""},

		{"replacement", "", "deny git push ANY", "allow git push ANY", "replaces: deny git push ANY"},
		{"replacement drops the reason", "", "ask git push reason \"why\"", "deny git push", "replaces: ask git push"},
		{"replacement, quoted otherwise", "", "deny git 'push'", "allow git push", "replaces: deny git push"},
		{"two verbs on file", "", "allow git push\ndeny git push", "allow git push", "replaces: deny git push"},
		{"a global rule is not replaced", "deny git push ANY", "", "allow git push ANY", hidden + "global: deny git push ANY"},
		{"replacement under a global deny", "deny git ANY", "deny git push ANY", "allow git push ANY", hidden + "global: deny git ANY"},
		{"replacement under a project deny", "", "deny git ANY\nask git push ANY", "allow git push ANY", hidden + "project: deny git ANY"},
		{"replaced deny over a broader allow", "allow git ANY", "deny git push ANY", "allow git push ANY", "replaces: deny git push ANY"},
		{"replaced deny over a broader ask", "ask git ANY", "deny git push ANY", "allow git push ANY", "replaces: deny git push ANY; still asked: git ANY"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := assessed(t, "sandbox dangerously-none\n"+c.global, c.project, c.opt); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func assessed(t *testing.T, global, project, opt string) string {
	t.Helper()
	policy, err := parseTiers(global, project, "/p/.shizo")
	if err != nil {
		t.Fatal(err)
	}
	l, err := parseRuleLine(opt)
	if err != nil {
		t.Fatal(err)
	}
	o := assess(option{rule: l.rule}, policy)
	if o.covered != nil {
		return "hidden by " + describe(*o.covered)
	}
	return strings.Join(o.notes, "; ")
}

func TestAssessOverrides(t *testing.T) {
	const npm, lifts = "deny npm ANY", "overrides global: deny npm ANY"
	for _, c := range []struct{ name, global, project, opt, want string }{
		{"allow over deny", npm, "", "allow npm test", lifts},
		{"ask over deny", npm, "", "ask npm test", lifts},
		{"deny is not lifted by deny", npm, "", "deny npm test", "hidden by global: deny npm ANY"},
		{"a global ask does not hide a lifted deny", npm + "\nask npm test", "", "ask npm test", lifts},
		{"a project deny still hides", npm, "deny npm ANY", "allow npm test", "hidden by project: deny npm ANY"},
		{"not within", "deny npm run ANY", "", "allow npm ANY", "still denied: npm run ANY"},
		{"one of two lifted", npm + "\ndeny npm HAS -g", "", "allow npm install ANY", lifts + "; still denied: npm HAS -g"},
		{"lifted before", npm, "allow npm ANY", "allow npm test", "hidden by project: allow npm ANY"},
		{"lifted before, now stricter", npm, "allow npm ANY", "deny npm test", ""},
		{"lifted before in part", npm, "allow npm test", "deny npm ANY", ""},
		{"lifted before elsewhere", npm, "allow npm test", "deny npm install", "hidden by global: deny npm ANY"},
		{"lifted as a whole before", "deny npm run ANY", "allow npm run ANY", "allow npm ANY", ""},
		{"lifted before for piped input", "deny STDIN npm ANY", "allow STDIN npm x ANY", "allow npm x ANY", ""},
		{"lifted before in part for piped input", "deny STDIN npm ANY", "allow STDIN npm x", "allow npm x ANY", "still denied: STDIN npm ANY"},
		{"lifted before by path", "deny /bin/npm ANY", "allow /bin/npm test", "allow npm test", ""},
		{"replaces the rule that lifted", npm, "allow npm test", "deny npm test", "replaces: allow npm test"},
		{"global allow is not lifted", "allow npm ANY", "", "allow npm test", "hidden by global: allow npm ANY"},
	} {
		if got := assessed(t, "sandbox nono\n"+c.global, c.project, c.opt); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestCoverageAgreesWithDecide(t *testing.T) {
	rng := rand.New(rand.NewPCG(27, 1))
	pick := func(from []string) string { return from[rng.IntN(len(from))] }
	binA, binB := t.TempDir(), t.TempDir()
	testenv.WriteExe(t, binA, "git")
	testenv.WriteExe(t, binA, "npm")
	testenv.WriteExe(t, binB, "git")
	t.Setenv("PATH", binA+":"+binB)
	t.Setenv("NONO_CAP_FILE", "")
	env := addEnviron()
	names := []string{"git", "git", "npm", binA + "/git", binB + "/git"}
	words := []string{"push", "git", "-f", "-rf", "-r", "--x", "--x=1", "--x=1=2", "--x=2", "-f=1"}
	some := func(n int) (out []string) {
		for range rng.IntN(n + 1) {
			out = append(out, pick(words))
		}
		return out
	}
	quoteAll := func(in []string) string {
		out := []string{}
		for _, w := range in {
			q, _ := gate.QuoteLiteral(w)
			out = append(out, q)
		}
		return strings.Join(out, " ")
	}
	verbs := []string{"allow", "ask", "deny"}
	randomRule := func() string {
		verb, head := pick(verbs), quoteAll(append([]string{pick(names)}, some(2)...))
		if rng.IntN(5) == 0 {
			verb += " STDIN"
		}
		switch rng.IntN(5) {
		case 0:
			return verb + " " + head
		case 1:
			return verb + " " + head + " HAS " + pick([]string{"-f", "-rf", "--x", "--x=", "--x=1", "push"})
		case 2:
			return verb + " ANY " + quoteAll(some(2))
		case 3:
			return verb + " " + head + " ANY " + quoteAll(some(2))
		}
		return verb + " " + head + " ANY"
	}

	hidden, shown, replaced := 0, 0, 0
	for range 600 {
		global := "sandbox nono\ntrust " + binA + "\ntrust " + binB + "\n" +
			pick([]string{"", "ask STDIN ANY\n", "deny STDIN ANY\n"})
		for range rng.IntN(3) {
			global += randomRule() + "\n"
		}
		argv := append([]string{pick(names)}, some(3)...)
		opts := slices.Concat(ruleOptions("allow", argv[0], argv), ruleOptions("ask", argv[0], argv), ruleOptions("deny", argv[0], argv))
		project := ""
		for range rng.IntN(3) {
			project += randomRule() + "\n"
		}
		for range rng.IntN(3) {
			project += opts[rng.IntN(len(opts))].line() + "\n"
		}
		before, err := parseTiers(global, project, "/p/.shizo")
		if err != nil {
			t.Fatal(err)
		}
		for range 6 {
			o := assess(opts[rng.IntN(len(opts))], before)
			merged, err := mergeRules(project, o.line())
			if err != nil {
				t.Fatal(err)
			}
			after, err := parseTiers(global, merged, "/p/.shizo")
			if err != nil {
				t.Fatal(err)
			}
			notes := strings.Join(o.notes, "; ")
			switch {
			case o.covered != nil:
				hidden++
			case strings.Contains(notes, "replaces:"):
				replaced++
			default:
				shown++
			}
			for range 12 {
				var cmd []string
				for _, tok := range o.rule.Tokens {
					if tok.Kind == gate.TokenLiteral {
						cmd = append(cmd, tok.Text)
					} else {
						cmd = append(cmd, some(2)...)
					}
				}
				if o.mode == modeHAS {
					cmd[len(cmd)-1] += pick([]string{"", "=1"})
					cmd = append(cmd, some(1)...)
				}
				if cmd[0] == "git" {
					cmd[0] = pick([]string{"git", binA + "/git", binB + "/git"})
				}
				line := quoteAll(cmd)
				if rng.IntN(3) == 0 {
					line += " < /dev/null"
				}
				was, _ := gate.Decide(line, "/p", before, env)
				is, logs := gate.Decide(line, "/p", after, env)
				if o.covered != nil && was.Kind != is.Kind {
					t.Fatalf("%q is hidden because of %q, but turns %q from %s to %s\nglobal:\n%s\nproject:\n%s",
						o.line(), describe(*o.covered), line, was.Kind, is.Kind, global, project)
				}
				if o.covered == nil && o.rule.Action != "deny" && is.Kind == gate.KindDeny &&
					strings.HasPrefix(is.Reason, "denied by rule") && !strings.Contains(notes, "still denied:") {
					t.Fatalf("%q has no note that %q is still denied by %q\nglobal:\n%s\nproject:\n%s",
						o.line(), line, logs[0].Rule, global, project)
				}
			}
		}
	}
	if hidden < 300 || shown < 300 || replaced < 100 {
		t.Errorf("too few cases: %d hidden, %d shown, %d replaced", hidden, shown, replaced)
	}
}
