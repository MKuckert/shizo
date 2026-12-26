package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
)

const nonoGlobal = "sandbox nono\ntrust $BIN\n"

func newOverrides(t *testing.T, global, project string) *fixture {
	t.Helper()
	swap(t, &euidFn, func() int { return 1000 })
	f := newFixture(t)
	f.exe("git", "npm", "python3")
	return f.install(global, project)
}

func TestProjectOverridesGlobalRules(t *testing.T) {
	for _, c := range []struct {
		name, global, project string
		allow, ask, deny      []string
	}{
		{"exact within ANY", "deny npm ANY", "allow npm test",
			[]string{"npm test", "$BIN/npm test"}, nil, []string{"npm install", "npm", "npm test x"}},
		{"same rule", "deny npm ANY", "allow npm ANY", []string{"npm", "npm install"}, nil, nil},
		{"longer prefix", "deny git push ANY", "allow git push origin ANY",
			[]string{"git push origin", "git push origin x"}, nil, []string{"git push", "git push x"}},
		{"broader project rule", "deny git push ANY", "allow git ANY", []string{"git log"}, nil, []string{"git push", "git push x"}},
		{"HAS stays denied", "deny git push HAS --force", "allow git push ANY",
			[]string{"git push", "git push x"}, nil, []string{"git push --force", "git push x --force=1"}},
		{"HAS after a shorter prefix", "deny git HAS -c", "allow git log ANY",
			[]string{"git log"}, nil, []string{"git log -c", "git log x -c"}},
		{"HAS with the flag in the rule", "deny git HAS -c", "allow git log -c ANY", []string{"git log -c x"}, nil, []string{"git log x -c"}},
		{"stdin", "deny STDIN python3 ANY", "allow python3 ANY", []string{"python3 x"}, nil, []string{"python3 x < y"}},
		{"stdin on both sides", "deny STDIN python3 ANY", "allow STDIN python3 ANY", []string{"python3 x < y"}, []string{"python3 x"}, nil},
		{"stdin in the project only", "deny python3 ANY", "allow STDIN python3 ANY", []string{"python3 x < y"}, nil, []string{"python3 x"}},
		{"global path", "deny $BIN/npm ANY", "allow npm test", nil, nil, []string{"npm test"}},
		{"project path", "deny npm ANY", "allow $BIN/npm test", []string{"npm test"}, nil, []string{"npm install"}},
		{"inner ANY", "deny npm ANY", "allow npm ANY test", nil, nil, []string{"npm test", "npm run test"}},
		{"leading ANY", "deny ANY", "allow ANY test", nil, nil, []string{"npm test"}},
		{"only ANY", "deny ANY", "allow ANY", nil, nil, []string{"npm test"}},

		{"project ask over deny", "deny git push ANY", "ask git push ANY", nil, []string{"git push x"}, nil},
		{"project allow over ask", "ask git push ANY", "allow git push origin", []string{"git push origin"}, []string{"git push x"}, nil},
		{"project ask keeps precedence", "deny npm ANY", "allow npm ANY\nask npm install", []string{"npm test"}, []string{"npm install"}, nil},
		{"project deny keeps precedence", "deny npm ANY", "allow npm ANY\ndeny npm install", []string{"npm test"}, nil, []string{"npm install"}},
		{"global allow overrides nothing", "deny npm ANY\nallow npm test", "allow git log", nil, nil, []string{"npm test"}},
		{"project ask against a global allow", "allow npm ANY", "ask npm test", []string{"npm install"}, []string{"npm test"}, nil},

		{"all global rules overridden", "deny npm ANY\ndeny npm test ANY\nask npm test", "allow npm test", []string{"npm test"}, nil, []string{"npm test x"}},
		{"one global rule left", "deny npm ANY\ndeny npm HAS -g", "allow npm install ANY",
			[]string{"npm install x"}, nil, []string{"npm install x -g"}},
		{"global ask left under a project ask", "deny npm ANY\nask npm test", "ask npm test", nil, []string{"npm test"}, nil},
		{"two project rules for two global ones", "deny git push ANY\ndeny git HAS --x", "allow git push ANY\nallow git push --x",
			[]string{"git push y", "git push --x"}, nil, []string{"git push y --x"}},

		{"chain", "deny npm ANY", "allow npm test", []string{"npm test && npm test"}, nil,
			[]string{"npm test && npm install", "npm test | npm install", "npm test $(npm install)"}},
		{"stdin directive", "deny python3 ANY", "allow python3 ANY", []string{"python3 x"}, nil, nil},
		{"unconditional denial", "deny env ANY", "allow env ANY", nil, nil, []string{"env x"}},
		{"structural denial", "deny npm ANY", "allow npm ANY", nil, nil, []string{"npm $x", "FOO=1 npm test"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOverrides(t, nonoGlobal+c.global+"\n", c.project+"\n")
			f.decides(kindAllow, c.allow...)
			for _, cmd := range c.ask {
				if got, _ := decide(cmd, f.proj, f.loads(), f.env); got.Kind != kindAsk && got.Kind != kindUndecided {
					t.Errorf("%q: got %s (%s), want ask", cmd, got.Kind, got.Reason)
				}
			}
			f.decides(kindDeny, c.deny...)

			f.write(true, strings.Replace(nonoGlobal, "nono", "dangerously-none", 1)+c.global+"\n")
			own, err := f.tier(false).read()
			if err != nil || len(own.overrides) > 0 {
				t.Errorf("dangerously-none: overrides %v, error %v", own.overrides, err)
			}
		})
	}
}

func TestOverridesKeepReasonAndStdinDirective(t *testing.T) {
	f := newOverrides(t, "stdin ask\n"+nonoGlobal+"deny npm ANY reason \"ask first\"\n", "allow npm test\n")
	f.decidesBecause(kindDeny, "denied by rule: deny npm ANY — ask first", "npm install")
	f.decidesBecause(kindAsk, "downgraded by stdin directive", "npm test < x")

	f.write(false, "")
	f.attest(false)
	f.decides(kindDeny, "npm test")
}

func TestNoOverridesWithoutSandbox(t *testing.T) {
	f := newOverrides(t, "sandbox dangerously-none\ntrust $BIN\ndeny npm ANY\nask git ANY\n", "allow npm test\nask npm ANY\nallow git ANY\n")
	f.decides(kindDeny, "npm test", "npm install")
	f.decides(kindAsk, "git log")
}

func TestOverridesNeedAttestation(t *testing.T) {
	const deny = "deny npm ANY reason \"ask first\"\n"
	const project = "allow npm test\n"
	for _, c := range []struct {
		name, before, after string
		valid               bool
	}{
		{"overridden rule added", "", deny, false},
		{"overridden rule removed", deny, "", false},
		{"overridden rule changed", deny, "deny npm test\n", false},
		{"verb changed", deny, "ask npm ANY\n", false},
		{"second overridden rule", deny, deny + "deny npm test\n", false},
		{"reason changed", deny, "deny npm ANY reason \"other\"\n", true},
		{"repeated with another reason", deny, deny + "deny npm ANY\n", true},
		{"unrelated rule added", deny, deny + "deny git push ANY\nallow npm ANY\n", true},
		{"rule the project does not override", "", "deny npm test HAS -g\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOverrides(t, nonoGlobal+c.before, project)
			f.loads()
			if f.install(nonoGlobal+c.after, ""); c.valid {
				f.loads()
			} else {
				f.denies("project rules changed since attestation")
				f.attest(false)
				f.decides(kindAllow, "npm test && npm test")
			}
		})
	}
}

func TestOverridesInCanonicalForm(t *testing.T) {
	const project = "allow npm test\nallow git push ANY\nallow STDIN python3 'a b'\n"
	form := func(global string) []string {
		t.Helper()
		cfg, err := parseTier("sandbox nono\n"+global, tierScope{})
		if err != nil {
			t.Fatal(err)
		}
		own, err := parseTier(project, projectScope(cfg, "/repo/.shizo"))
		if err != nil {
			t.Fatal(err)
		}
		return own.canonical()
	}
	plain := form("")
	if got := form("deny git push HAS --force\nallow npm ANY\ndeny npm install\n"); !slices.Equal(got, plain) {
		t.Errorf("without overrides: got %q, want %q", got, plain)
	}
	const want = "sha256:f135debe0e3af7bcbe3ac90355f91bd6ea2e276422b20a0fe4157ecbeed194e6"
	if got := hashCanonical(plain); got != want {
		t.Errorf("hash = %s, want %s; a changed hash voids every attestation and needs a new normVersion", got, want)
	}
	got := form("deny npm ANY reason \"x\"\nask git ANY\ndeny STDIN python3 'a b'\ndeny npm ANY\n")
	lines := []string{`overrides ask "git" ANY`, `overrides deny "npm" ANY`, `overrides deny STDIN "python3" "a b"`}
	if !slices.Equal(got, slices.Concat(plain, lines)) {
		t.Errorf("got %q\nwant %q followed by %q", got, plain, lines)
	}
}

func TestCommandsShowOverrides(t *testing.T) {
	const line = "overrides global: deny npm ANY\n"
	f := newOverrides(t, nonoGlobal+"deny npm ANY reason \"ask first\"\ndeny git push ANY\n", "")
	f.write(false, "# tests\nallow npm test\nallow npm run ANY\n")
	f.run(0, line, "", "attest")
	if strings.Count(f.out, "overrides global") != 1 {
		t.Errorf("want one line per override:\n%s", f.out)
	}
	f.run(0, "$PROJ/.shizo:2: note: "+line+"0 error(s), 0 warning(s)\n", "", "validate")
	f.run(0, ".shizo:2: note: "+line, "", "validate", "--project", ".shizo")
	f.run(0, "attested global tier", "", "attest", "--global")
	if strings.Contains(f.out, "overrides") {
		t.Errorf("the global tier overrides nothing:\n%s", f.out)
	}
	f.run(0, "decision: allow", "", "test", "--assume-sandboxed", "npm test")

	f.write(false, "allow git push origin\n")
	f.run(1, "- overrides deny \"npm\" ANY\n", "", "attest", "--diff")
	f.run(1, "+ overrides deny \"git\" \"push\" ANY\n", "", "attest", "--diff")
	os.Remove(globalRulesPath())
	f.run(0, "0 error(s), 0 warning(s)", "", "validate", "--project", ".shizo")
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
		global, err := parseTier("sandbox "+c.sandbox+"\n"+c.global, tierScope{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range validateFile("x", "# project\n"+c.project, projectScope(global, "/p/.shizo")) {
			got = append(got, fmt.Sprintf("%d %s: %s", f.line, f.level, f.msg))
		}
		if strings.Join(got, "; ") != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestOverridesStayWithinTheGlobalRule(t *testing.T) {
	rng := rand.New(rand.NewPCG(17, 1))
	pick := func(from []string) string { return from[rng.IntN(len(from))] }
	paths := []string{"/a/git", "/b/git", "/a/npm"}
	words := []string{"push", "git", "npm", "-f", "-rf", "-r", "-f=1", "--x", "--x=", "--x=1", "--x=1=2"}
	flags := append([]string{"-fr", "-"}, words...)
	some := func(n int) (out []string) {
		for range rng.IntN(n + 1) {
			out = append(out, pick(words))
		}
		return out
	}
	randomRule := func(action string) rule {
		r := newRule(action, append([]string{pick(append([]string{"git", "npm"}, paths...))}, some(2)...))
		anyTok := ruleToken{kind: tokANY}
		switch rng.IntN(6) {
		case 0, 1:
			r.tokens = append(r.tokens, anyTok)
		case 2, 3:
			r.tokens = append(r.tokens, ruleToken{kind: tokHAS}, ruleToken{text: pick(flags)})
		case 4:
			r.tokens = slices.Insert(r.tokens, rng.IntN(len(r.tokens)+1), anyTok)
		}
		r.stdinOnly = rng.IntN(4) == 0
		return r
	}
	commandFor := func(r rule) []string {
		var argv []string
		for i, tok := range r.tokens {
			switch {
			case tok.kind == tokANY:
				argv = append(argv, some(3)...)
			case tok.kind == tokHAS:
				argv = append(argv, some(2)...)
			case i > 0 && r.tokens[i-1].kind == tokHAS:
				argv = append(append(argv, pick([]string{tok.text, tok.text + "=1", tok.text + "1", "-r" + strings.TrimLeft(tok.text, "-")})), some(1)...)
			default:
				argv = append(argv, tok.text)
			}
		}
		return argv
	}

	overriding, matching := 0, 0
	for range 40000 {
		global, project := randomRule(pick([]string{verbDeny, verbAsk})), randomRule(pick([]string{verbAsk, verbAllow}))
		if !overrides(project, global) {
			continue
		}
		overriding++
		for range 15 {
			argv, resolved := commandFor(project), pick(paths)
			if len(argv) > 0 && strings.HasPrefix(argv[0], "/") {
				resolved = argv[0]
			}
			stdinFed := rng.IntN(2) == 0
			if len(argv) == 0 || !matchRule(argv, resolved, stdinFed, project) {
				continue
			}
			matching++
			if !matchRule(argv, resolved, stdinFed, global) {
				t.Fatalf("%q overrides %q, which does not match %q (%s, stdin %v)",
					renderRule(project), renderRule(global), argv, resolved, stdinFed)
			}
		}
	}
	if overriding < 500 || matching < 3000 {
		t.Errorf("too few cases: %d overriding pairs, %d matching commands", overriding, matching)
	}
}
