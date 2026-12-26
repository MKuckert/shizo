package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestValidateFile(t *testing.T) {
	f := newFixture(t)
	mkExe(t, f.proj, "node_modules/.bin/tool")
	for link, target := range map[string]string{"in": "node_modules", "out": f.bin} {
		if err := os.Symlink(target, f.proj+"/"+link); err != nil {
			t.Fatal(err)
		}
	}
	global := tierScope{}
	off, underCwd := tierScope{true, newConfig(), f.proj}, tierScope{true, trustGate(gateUnderCwd), f.proj}
	const dead, shadowed = "warning: rule has no effect", "rule is fully shadowed by deny rule"
	for _, c := range []struct {
		name, body string
		sc         tierScope
		want       []string
	}{
		{"clean", "returntype decision\nsandbox nono\ntrust $BIN\nallow git status ANY\ndeny git push ANY\nask rm HAS -rf\n", global, nil},
		{"no sandbox", "trust $BIN\nallow ls ANY\n", global, []string{"0 error: global tier must declare a sandbox directive"}},
		{"no sandbox needed", "deny ls ANY\n", off, nil},
		{"every error", "sandbox nono\nallow git status ANY\nwat is this\nallow ls ANY\nallow git ANY ANY\n", global,
			[]string{"3 error: unknown directive: wat", "5 error: "}},
		{"dead rules", "sandbox nono\nallow eval ANY\ndeny env ANY\nallow cd ANY\n", global,
			[]string{"2 " + dead + `: "eval" is unconditionally denied`, "3 " + dead + `: "env" is uncond`, "4 " + dead + `: "cd" is a safe builtin`}},
		{"shadowed", "sandbox nono\ndeny git push ANY\nallow git push --force\nallow git status ANY\nask git push -f\n", global,
			[]string{"3 warning: allow " + shadowed, "5 warning: ask " + shadowed}},
		{"duplicate", "sandbox nono\nallow a\nallow a\n", global, []string{"3 warning: duplicate rule (first seen on line 2): allow a"}},
		{"dead STDIN rule", "stdin deny\nsandbox nono\nallow STDIN grep ANY\n", global, []string{"3 warning: STDIN allow rule has no effect"}},
		{"missing trust dir", "sandbox nono\ntrust /not/here/xyz\nallow ls ANY\n", global,
			[]string{"2 warning: trusted directory does not exist: /not/here/xyz"}},
		{"ignored in a project", "trust node_modules\nreturntype automode\nstdin deny\ndeny rm ANY\n", off,
			[]string{"1 warning: project trust is ignored: the global project-trust gate is off", "2 warning: directive ignored in project tier", "3 warning: directive ignored in project tier"}},
		{"default deny", "default deny\nallow git log\n", off, nil},
		{"default deny in the global tier", "sandbox nono\ndefault deny\n", global, []string{"2 error: default belongs in the project's .shizo"}},
		{"bad default lines", "default ask\ndefault deny\ndefault deny\nallow git log\ndefault deny\n", off,
			[]string{"1 error: default must be deny", "3 error: duplicate default", "5 error: directive after rules"}},
		{"outside the fence", "trust /tmp/evil\n", underCwd, []string{"1 warning: project trust is ignored: the directory must be inside the project directory"}},
		{"honored but missing", "trust nope\n", underCwd, []string{"1 warning: trusted directory does not exist"}},
		{"honored", "trust node_modules/.bin\ntrust in\n", underCwd, nil},
		{"through a symlink", "trust out\n", underCwd, []string{"1 warning: trusted directory leads out of the project"}},
		{"malformed trust", "trust node_modules/.bin extra\ntrust ''\ntrust\n", underCwd,
			[]string{"1 warning: project trust is ignored: malformed line", "2 warning: project trust is ignored: malformed line", "3 warning: project trust is ignored: malformed line"}},
	} {
		got := validateFile("rules", f.expand(c.body), c.sc)
		ok := len(got) == len(c.want)
		for i := 0; ok && i < len(got); i++ {
			ok = strings.HasPrefix(fmt.Sprintf("%d %s: %s", got[i].line, got[i].level, got[i].msg), c.want[i])
		}
		if !ok {
			t.Errorf("%s:\n got %v\nwant %q", c.name, got, c.want)
		}
	}
}

func TestDenyShadowsAllow(t *testing.T) {
	lit := func(s string) ruleToken { return ruleToken{text: s, kind: tokLiteral} }
	any := ruleToken{kind: tokANY}
	has := ruleToken{kind: tokHAS}
	mk := func(toks ...ruleToken) rule { return rule{tokens: toks} }

	cases := []struct {
		name string
		a, d rule
		want bool
	}{
		{"prefix+any shadows", mk(lit("git"), lit("push"), lit("--force")), mk(lit("git"), lit("push"), any), true},
		{"different subcmd", mk(lit("git"), lit("status"), any), mk(lit("git"), lit("push"), any), false},
		{"exact literal", mk(lit("rm"), lit("-rf")), mk(lit("rm"), lit("-rf")), true},
		{"closed deny, longer allow", mk(lit("rm"), lit("-rf")), mk(lit("rm")), false},
		{"deny ANY shadows all", mk(lit("anything"), any), mk(any), true},
		{"has never shadows", mk(lit("git"), lit("push")), mk(lit("git"), has, lit("-c")), false},
		{"bare deny shadows abs allow", mk(lit("/usr/bin/git"), lit("push"), any), mk(lit("git"), lit("push"), any), true},
		{"abs deny cannot shadow bare allow", mk(lit("git"), lit("push"), any), mk(lit("/usr/bin/git"), lit("push"), any), false},
		{"abs deny cannot shadow diff abs", mk(lit("/opt/bin/git"), lit("push"), any), mk(lit("/usr/bin/git"), lit("push"), any), false},
		{"abs deny same path shadows", mk(lit("/usr/bin/git"), lit("push"), any), mk(lit("/usr/bin/git"), lit("push"), any), true},
	}
	for _, c := range cases {
		if got := denyShadows(c.a, c.d); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestRunValidate(t *testing.T) {
	f := newFixture(t)
	f.run(1, "unreadable", "", "validate")
	f.run(2, "", "", "validate", "--bogus")
	good := writeFile(t, f.root, "good", "sandbox nono\nallow ls ANY\n")
	f.run(0, "", "", "validate", good)

	f.write(true, "sandbox nono\nallow ls ANY\n")
	f.run(0, "$PROJ/.shizo: not present, skipped\n0 error(s), 0 warning(s)\n", "", "validate")
	bad := writeFile(t, f.root, "bad", "sandbox nono\nallow ls ANY\nwat is this\n")
	f.run(1, "bad:3: error:", "", "validate", bad)

	writeFile(t, f.proj, "node_modules/x", "")
	rules := writeFile(t, f.proj, ".shizo", "sandbox nono\ntrust /opt/x\n")
	f.run(0, "", "", "validate", rules)
	f.run(0, "project-trust gate is off", "", "validate", "--project", rules)
	f.write(true, "sandbox nono\nproject-trust under-cwd\nallow ls ANY\n")
	f.run(0, "inside the project directory", "", "validate", "--project", rules)

	f.write(false, "trust node_modules\n")
	if f.run(0, "", "", "validate", "--project", ".shizo"); strings.Contains(f.out, ": warning:") {
		t.Errorf("an honored trust line given relatively must not warn: %s", f.out)
	}
}

func TestLintTrustDir(t *testing.T) {
	file := writeFile(t, t.TempDir(), "afile", "x")
	if got := lintTrustDir(file, tierScope{}); len(got) != 1 || !strings.Contains(got[0], "not a directory") {
		t.Errorf("got %q", got)
	}
}
