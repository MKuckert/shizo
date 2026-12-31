package gate

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"shizo/src/testenv"
)

const nonoGlobal = "sandbox nono\ntrust $BIN\n"

func newOverrides(t *testing.T, global, project string) *fixture {
	t.Helper()
	testenv.Swap(t, &euid, func() int { return 1000 })
	f := newFixture(t)
	f.Exe("git", "npm", "python3")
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
		{"any stdin", "ask STDIN ANY", "allow python3 ANY", []string{"python3 x"}, []string{"python3 x < y"}, nil},
		{"any stdin on both sides", "ask STDIN ANY", "allow STDIN python3 ANY", []string{"python3 x < y"}, []string{"python3 x", "npm test < x"}, nil},
		{"unconditional denial", "deny env ANY", "allow env ANY", nil, nil, []string{"env x"}},
		{"structural denial", "deny npm ANY", "allow npm ANY", nil, nil, []string{"npm $x", "FOO=1 npm test"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOverrides(t, nonoGlobal+c.global+"\n", c.project+"\n")
			f.decides(KindAllow, c.allow...)
			for _, cmd := range c.ask {
				if got, _ := Decide(cmd, f.Proj, f.loads(), f.env); got.Kind != KindAsk && got.Kind != KindUndecided {
					t.Errorf("%q: got %s (%s), want ask", cmd, got.Kind, got.Reason)
				}
			}
			f.decides(KindDeny, c.deny...)

			f.WriteTier(true, strings.Replace(nonoGlobal, "nono", "dangerously-none", 1)+c.global+"\n")
			own, err := f.tier(false).Read()
			if err != nil || len(own.overrides) > 0 {
				t.Errorf("dangerously-none: overrides %v, error %v", own.overrides, err)
			}
		})
	}
}

func TestOverridesKeepReasonAndStdinRule(t *testing.T) {
	f := newOverrides(t, nonoGlobal+"deny npm ANY reason \"ask first\"\nask STDIN ANY\n", "allow npm test\n")
	f.decidesBecause(KindDeny, "denied by rule: deny npm ANY — ask first", "npm install")
	f.decidesBecause(KindAsk, "ask rule: ask STDIN ANY", "npm test < x")

	f.WriteTier(false, "")
	f.attest(false)
	f.decides(KindDeny, "npm test")
}

func TestNoOverridesWithoutSandbox(t *testing.T) {
	f := newOverrides(t, "sandbox dangerously-none\ntrust $BIN\ndeny npm ANY\nask git ANY\n", "allow npm test\nask npm ANY\nallow git ANY\n")
	f.decides(KindDeny, "npm test", "npm install")
	f.decides(KindAsk, "git log")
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
				f.decides(KindAllow, "npm test && npm test")
			}
		})
	}
}

func TestOverridesInCanonicalForm(t *testing.T) {
	const project = "allow npm test\nallow git push ANY\nallow STDIN python3 'a b'\n"
	form := func(global string) []string {
		t.Helper()
		parent, err := ParseTier("sandbox nono\n"+global, TierScope{})
		if err != nil {
			t.Fatal(err)
		}
		own, err := ParseTier(project, ProjectScope(parent, "/repo/.shizo"))
		if err != nil {
			t.Fatal(err)
		}
		return own.Canonical()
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
	randomRule := func(action string) Rule {
		r := NewRule(action, append([]string{pick(append([]string{"git", "npm"}, paths...))}, some(2)...))
		anyTok := RuleToken{Kind: TokenANY}
		switch rng.IntN(6) {
		case 0, 1:
			r.Tokens = append(r.Tokens, anyTok)
		case 2, 3:
			r.Tokens = append(r.Tokens, RuleToken{Kind: TokenHAS}, RuleToken{Text: pick(flags)})
		case 4:
			r.Tokens = slices.Insert(r.Tokens, rng.IntN(len(r.Tokens)+1), anyTok)
		}
		r.StdinOnly = rng.IntN(4) == 0
		return r
	}
	commandFor := func(r Rule) []string {
		var argv []string
		for i, tok := range r.Tokens {
			switch {
			case tok.Kind == TokenANY:
				argv = append(argv, some(3)...)
			case tok.Kind == TokenHAS:
				argv = append(argv, some(2)...)
			case i > 0 && r.Tokens[i-1].Kind == TokenHAS:
				argv = append(append(argv, pick([]string{tok.Text, tok.Text + "=1", tok.Text + "1", "-r" + strings.TrimLeft(tok.Text, "-")})), some(1)...)
			default:
				argv = append(argv, tok.Text)
			}
		}
		return argv
	}

	overriding, matching := 0, 0
	for range 40000 {
		global, project := randomRule(pick([]string{VerbDeny, VerbAsk})), randomRule(pick([]string{VerbAsk, VerbAllow}))
		if !project.overrides(global) {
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
					project, global, argv, resolved, stdinFed)
			}
		}
	}
	if overriding < 500 || matching < 3000 {
		t.Errorf("too few cases: %d overriding pairs, %d matching commands", overriding, matching)
	}
}

func TestCovers(t *testing.T) {
	for _, c := range []struct {
		have, opt string
		want      bool
	}{
		{"git ANY", "git push", true},
		{"git ANY", "git push ANY", true},
		{"git ANY", "git HAS -f", true},
		{"git push", "git push", true},
		{"git push", "git push ANY", false},
		{"git ANY", "ANY", false},
		{"git HAS -f", "git push HAS -f", true},
		{"git HAS -f", "git push -f ANY", true},
		{"git HAS -f", "git push ANY", false},
		{"ANY push", "git push", true},
		{"ANY push", "push", false},
		{"ANY push", "git push ANY", false},
		{"git ANY push", "git push", true},
		{"git ANY push", "git ANY push", false},
		{"git ANY push", "git ANY pull", false},
		{"git push ANY", "git status ANY", false},
		{"rm", "rm -rf", false},
		{"git HAS -c", "git push", false},
		{"git", "ANY push", false},
		{"ANY", "git ANY", true},
		{"ANY", "ANY push", true},
		{"ANY", "STDIN ANY push", true},
		{"STDIN ANY", "ANY push", false},
		{"STDIN ANY", "STDIN ANY push", true},
		{"ANY push", "ANY git push", false},
		{"git ANY", "/usr/bin/git push ANY", true},
		{"/usr/bin/git ANY", "git push ANY", false},
		{"/usr/bin/git ANY", "/opt/bin/git push ANY", false},
		{"/usr/bin/git ANY", "/usr/bin/git push ANY", true},
	} {
		if got := mkRule(t, c.have).Covers(mkRule(t, c.opt)); got != c.want {
			t.Errorf("%q covers %q: %v, want %v", c.have, c.opt, got, c.want)
		}
	}
}

func TestOverlaps(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"git push", "git push", true},
		{"git push", "git pull", false},
		{"git push ANY", "git ANY", true},
		{"git push ANY", "git pull ANY", false},
		{"git push", "git ANY", true},
		{"git HAS -f", "git push", false},
		{"git HAS -f", "git push ANY", true},
		{"/bin/git ANY", "git ANY", true},
		{"/bin/git ANY", "/opt/git ANY", false},
		{"npm ANY", "ANY test", true},
		{"STDIN git push", "git push", true},
		{"/bin/git push", "/opt/git ANY", false},
		{"git push", "npm ANY", false},
		{"git npm", "ANY npm", true},
		{"git push", "ANY npm", false},
		{"npm a b ANY", "ANY test", true},
	} {
		a, b := mkRule(t, c.a), mkRule(t, c.b)
		if got := a.Overlaps(b); got != c.want {
			t.Errorf("%q overlaps %q: %v, want %v", c.a, c.b, got, c.want)
		}
		if got := b.Overlaps(a); got != c.want {
			t.Errorf("%q overlaps %q: %v, want %v", c.b, c.a, got, c.want)
		}
	}
	if !mkRule(t, "git").Overlaps(mkRule(t, "ANY /bin/git")) {
		t.Error("both match git typed as /bin/git")
	}
}

func TestPolicyOverrides(t *testing.T) {
	project, global := NewRule(VerbAllow, []string{"npm"}), NewRule(VerbDeny, []string{"npm"})
	fromProject := global
	fromProject.Project = true
	leadingANY := NewRule(VerbAllow, nil, RuleToken{Kind: TokenANY}, RuleToken{Text: "npm"})
	denyAll := NewRule(VerbDeny, nil, RuleToken{Kind: TokenANY})
	for _, c := range []struct {
		name, sandbox   string
		project, global Rule
		want            bool
	}{
		{"weaker rule within", "nono", project, global, true},
		{"needs sandbox nono", "dangerously-none", project, global, false},
		{"a project rule is not lifted", "nono", project, fromProject, false},
		{"a leading ANY lifts nothing", "nono", leadingANY, denyAll, false},
	} {
		if got := (&Policy{SandboxMode: c.sandbox}).Overrides(c.project, c.global); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestEmptyFlagIsNeverOverridden(t *testing.T) {
	f := newOverrides(t, nonoGlobal+"deny git HAS ''\nallow git ANY\n", "allow git HAS ''\n")
	f.decides(KindDeny, "git log ''")
}

func TestStricter(t *testing.T) {
	for _, c := range []struct {
		verb, than string
		want       bool
	}{
		{VerbDeny, VerbAsk, true}, {VerbAsk, VerbAllow, true}, {VerbDeny, VerbAllow, true},
		{VerbAsk, VerbDeny, false}, {VerbAllow, VerbAsk, false}, {VerbAsk, VerbAsk, false}, {"", VerbDeny, true},
	} {
		if got := Stricter(c.verb, c.than); got != c.want {
			t.Errorf("%q stricter than %q: %v", c.verb, c.than, got)
		}
	}
}

func TestOverridesNeedAWeakerVerb(t *testing.T) {
	verbs := []string{VerbAllow, VerbAsk, VerbDeny}
	for i, project := range verbs {
		for j, global := range verbs {
			words := []string{"npm", "test"}
			if got := NewRule(project, words).overrides(NewRule(global, words)); got != (i < j) {
				t.Errorf("%s over %s: %v", project, global, got)
			}
		}
	}
}
