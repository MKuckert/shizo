package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

func TestValidateFile(t *testing.T) {
	f := newFixture(t)
	testenv.WriteExe(t, f.Proj, "node_modules/.bin/tool")
	for link, target := range map[string]string{"in": "node_modules", "out": f.Bin} {
		if err := os.Symlink(target, f.Proj+"/"+link); err != nil {
			t.Fatal(err)
		}
	}
	global := gate.TierScope{}
	gated, err := gate.ParseTier("project-trust under-cwd\nsandbox nono\n", global)
	if err != nil {
		t.Fatal(err)
	}
	off, underCwd := gate.ProjectScope(gate.NewConfig(), f.Proj+"/.shizo"), gate.ProjectScope(gated, f.Proj+"/.shizo")
	const dead, shadowed = "warning: rule has no effect", "rule is fully shadowed by deny rule"
	for _, c := range []struct {
		name, body string
		sc         gate.TierScope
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
		got := validateFile("rules", f.Expand(c.body), c.sc)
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
	lit := func(s string) gate.RuleToken { return gate.RuleToken{Text: s, Kind: gate.TokLiteral} }
	any := gate.RuleToken{Kind: gate.TokANY}
	has := gate.RuleToken{Kind: gate.TokHAS}
	mk := func(toks ...gate.RuleToken) gate.Rule { return gate.Rule{Tokens: toks} }

	cases := []struct {
		name string
		a, d gate.Rule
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
	good := testenv.WriteFile(t, f.Root, "good", "sandbox nono\nallow ls ANY\n")
	f.run(0, "", "", "validate", good)

	f.WriteTier(true, "sandbox nono\nallow ls ANY\n")
	f.run(0, "$PROJ/.shizo: not present, skipped\n0 error(s), 0 warning(s)\n", "", "validate")
	bad := testenv.WriteFile(t, f.Root, "bad", "sandbox nono\nallow ls ANY\nwat is this\n")
	f.run(1, "bad:3: error:", "", "validate", bad)

	testenv.WriteFile(t, f.Proj, "node_modules/x", "")
	rules := testenv.WriteFile(t, f.Proj, ".shizo", "sandbox nono\ntrust /opt/x\n")
	f.run(0, "", "", "validate", rules)
	f.run(0, "project-trust gate is off", "", "validate", "--project", rules)
	f.WriteTier(true, "sandbox nono\nproject-trust under-cwd\nallow ls ANY\n")
	f.run(0, "inside the project directory", "", "validate", "--project", rules)

	f.WriteTier(false, "trust node_modules\n")
	if f.run(0, "", "", "validate", "--project", ".shizo"); strings.Contains(f.out, ": warning:") {
		t.Errorf("an honored trust line given relatively must not warn: %s", f.out)
	}
}

func TestLintTrustDir(t *testing.T) {
	file := testenv.WriteFile(t, t.TempDir(), "afile", "x")
	if got := lintTrustDir(file, gate.TierScope{}); len(got) != 1 || !strings.Contains(got[0], "not a directory") {
		t.Errorf("got %q", got)
	}
}

func TestValidateWarnsAboutBlockedProjectRules(t *testing.T) {
	const blocked = "2 warning: allow rule has no effect: it doesn't override the stricter global rule "
	for _, c := range []struct{ name, sandbox, global, project, want string }{
		{"inner ANY", "nono", "deny npm ANY reason \"x\"", "allow npm ANY test", blocked + `"deny npm ANY": allow npm ANY test`},
		{"global ask", "nono", "ask npm ANY", "allow npm ANY test", blocked + `"ask npm ANY": allow npm ANY test`},
		{"overridden by another rule", "nono", "deny npm ANY", "allow npm ANY test\nallow npm x ANY", "3 note: overrides global: deny npm ANY"},
		{"another rule overrides elsewhere", "nono", "deny npm ANY", "allow npm ANY test\nallow npm run build",
			blocked + `"deny npm ANY": allow npm ANY test; 3 note: overrides global: deny npm ANY`},
		{"same rule with an inner ANY", "nono", "deny npm ANY test", "allow npm ANY test", blocked + `"deny npm ANY test": allow npm ANY test`},
		{"flag before an inner ANY", "nono", "deny npm HAS -g", "allow npm -g ANY test", blocked + `"deny npm HAS -g": allow npm -g ANY test`},
		{"leading ANY", "nono", "deny ANY", "allow ANY test", blocked + `"deny ANY": allow ANY test`},
		{"leading ANY, override elsewhere", "nono", "deny ANY", "allow ANY test\nallow npm install",
			blocked + `"deny ANY": allow ANY test; 3 note: overrides global: deny ANY`},
		{"leading ANY, open override", "nono", "deny ANY", "allow ANY test\nallow npm ANY", "3 note: overrides global: deny ANY"},
		{"leading ANY that may be the command", "nono", "deny ANY", "allow ANY npm\nallow /bin/npm", "3 note: overrides global: deny ANY"},
		{"leading ANY next to an override", "nono", "deny ANY", "allow ANY test\nallow npm test", "3 note: overrides global: deny ANY"},
		{"partly blocked", "nono", "deny git push HAS --force", "allow git push ANY", ""},
		{"longer global rule", "nono", "deny npm run ANY", "allow npm ANY test", ""},
		{"global STDIN rule", "nono", "deny STDIN npm ANY", "allow npm ANY test", ""},
		{"same verb", "nono", "ask npm ANY", "ask npm ANY test", ""},
		{"weaker global rule", "nono", "allow npm ANY", "ask npm ANY test", ""},
		{"project deny", "nono", "deny npm ANY", "deny npm test", ""},
		{"no sandbox", "dangerously-none", "deny npm ANY", "allow npm test", blocked + `"deny npm ANY": allow npm test`},
		{"no sandbox, HAS", "dangerously-none", "deny git HAS -c", "allow git -c ANY", blocked + `"deny git HAS -c": allow git -c ANY`},
	} {
		global, err := gate.ParseTier("sandbox "+c.sandbox+"\n"+c.global, gate.TierScope{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range validateFile("x", "# project\n"+c.project, gate.ProjectScope(global, "/p/.shizo")) {
			got = append(got, fmt.Sprintf("%d %s: %s", f.line, f.level, f.msg))
		}
		if strings.Join(got, "; ") != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestCommandsRefuseLargeProjectTier(t *testing.T) {
	const reason = "project rules are larger than 256 KiB"
	f := newFixture(t).install("sandbox nono\n", "")
	f.WriteTier(false, "allow ls ANY\n"+strings.Repeat("#", 256<<10))
	f.run(1, "", reason, "attest")
	f.run(1, "error: "+reason, "", "validate", "--project", ".shizo")
}

func TestValidateNamesTheLineTheHookDenies(t *testing.T) {
	const good = "sandbox dangerously-none\nallow git status ANY\n"
	for _, line := range []string{"deny tool ANY reason", "deny tool ANY reason \"a\x1b[2Kb\"", "allow tool ANY reason \"a\"", "deny tool ANY reason \"a"} {
		f := newFixture(t)
		f.WriteTier(true, good+line+"\n")
		denied, _ := gate.Decide("git status", f.Proj, gate.LoadPolicy(f.Root, f.Proj), gate.CurrentEnviron())
		got := validateFile("rules", good+line+"\n", gate.TierScope{})
		if len(got) != 1 || got[0].line != 3 || got[0].level != levelError || got[0].msg != denied.Reason || denied.Kind != gate.KindDeny {
			t.Errorf("%q: %+v, want one error on line 3: %+v", line, got, denied)
		}
	}
}

func TestValidateStarterRules(t *testing.T) {
	for _, f := range validateFile("starter", testenv.ReadFile(t, "../conf/global-rules.starter"), gate.TierScope{}) {
		if !strings.Contains(f.msg, "trusted directory does not exist") {
			t.Errorf("line %d: %s", f.line, f.msg)
		}
	}
}
