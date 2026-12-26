package gate

import (
	"path/filepath"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func summary(cfg *Config) string {
	var out []string
	for _, l := range cfg.Canonical() {
		switch l {
		case "returntype decision", "sandbox nono", "stdin ", "project-trust off":
		default:
			out = append(out, l)
		}
	}
	for _, l := range cfg.IgnoredTexts() {
		out = append(out, "ignored: "+l)
	}
	return strings.Join(out, "\n")
}

func TestLoadConfig(t *testing.T) {
	const under = "project-trust under-cwd\n"
	for _, c := range []struct{ name, global, project, want string }{
		{"defaults", "# global\nsandbox nono\n", "", ``},
		{"defaults spelled out", "returntype decision\nsandbox nono\nproject-trust off\n", "", ``},
		{"no project tier", "sandbox nono\ntrust /opt/bin\nallow git status ANY\ndeny git push ANY\n", "",
			`trust /opt/bin
allow "git" "status" ANY
deny "git" "push" ANY`},
		{"every directive", "returntype automode\nsandbox nono\nstdin ask\nproject-trust under-cwd\nask rm HAS -rf\n", "",
			`returntype automode
stdin ask
project-trust under-cwd
ask "rm" HAS "-rf"`},
		{"dangerously-none", "sandbox dangerously-none\nstdin deny\n", "", `sandbox dangerously-none
stdin deny`},
		{"STDIN", "sandbox nono\nallow tool 'STDIN'\ndeny STDIN python3 ANY\n", "", `allow "tool" "STDIN"
deny STDIN "python3" ANY`},
		{"the project loosens nothing", "sandbox nono\nallow ls ANY\n",
			"trust /evil/bin\nsandbox dangerously-none\nreturntype automode\nstdin deny\nproject-trust under-cwd\ndeny rm ANY\nallow git log\n",
			`allow "git" "log"
allow "ls" ANY
deny "rm" ANY
ignored: trust /evil/bin
ignored: sandbox dangerously-none
ignored: returntype automode
ignored: stdin deny
ignored: project-trust under-cwd`},
		{"default deny", "sandbox nono\nallow ls ANY\n", "# unattended\ndefault deny\nallow git log\n", `default deny
allow "git" "log"
allow "ls" ANY`},
		{"project trust needs the gate", "sandbox nono\n", "trust node_modules/.bin\n", `ignored: trust node_modules/.bin`},
		{"project trust, relative", under + "sandbox nono\n", "trust node_modules/.bin\n", under + `trust $PROJ/node_modules/.bin`},
		{"project trust, absolute", under + "sandbox nono\n", "trust $PROJ/node_modules/.bin\n", under + `trust $PROJ/node_modules/.bin`},
		{"project trust, project root", under + "sandbox nono\n", "trust .\n", under + `trust $PROJ`},
		{"project trust, outside", under + "sandbox nono\n",
			"trust /tmp/evil\ntrust ../sibling/bin\ntrust node_modules/.bin/../../../evil\ntrust $PROJ/../evil\ntrust ''\n",
			under + `ignored: trust /tmp/evil
ignored: trust ../sibling/bin
ignored: trust node_modules/.bin/../../../evil
ignored: trust $PROJ/../evil
ignored: trust ''`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).install(c.global, c.project)
			if got := summary(f.loads()); got != f.Expand(c.want) {
				t.Errorf("got\n%s\nwant\n%s", got, f.Expand(c.want))
			}
		})
	}
}

func TestLoadConfigRelativeProjectPath(t *testing.T) {
	f := newFixture(t).install("project-trust under-cwd\nsandbox nono\n", "trust bin\n")
	cfg := loadConfig(GlobalRulesPath(), ".shizo", f.Root)
	if want := filepath.Join(f.Proj, "bin"); cfg.denyAll || len(cfg.Trusted) != 1 || cfg.Trusted[0] != want {
		t.Errorf("trusted = %q (%s), want %s", cfg.Trusted, cfg.denyReason, want)
	}
}

func TestLoadConfigDeniesBadRules(t *testing.T) {
	f := newFixture(t)
	f.denies("global rules unreadable")
	for _, c := range []struct{ rules, want string }{
		{"allow ls ANY\n", "must declare a sandbox directive"},
		{"wat is this\n", "unknown directive"},
		{"returntype wat\n", "must be decision or automode"},
		{"returntype decision\nreturntype automode\n", "duplicate returntype"},
		{"sandbox wat\n", "must be nono or dangerously-none"},
		{"sandbox nono\nsandbox dangerously-none\n", "duplicate sandbox"},
		{"stdin wat\nsandbox nono\n", "must be allow, ask, or deny"},
		{"stdin ask\nstdin deny\nsandbox nono\n", "duplicate stdin"},
		{"project-trust anywhere\nsandbox nono\n", "must be off or under-cwd"},
		{"project-trust off\nproject-trust under-cwd\nsandbox nono\n", "duplicate project-trust"},
		{"sandbox nono\nallow ls ANY\nproject-trust under-cwd\n", "directive after rules"},
		{"allow ls ANY\ntrust /opt/homebrew/bin\n", "directive after rules"},
		{"trust relative/bin\n", "trust needs one absolute directory"},
		{"sandbox nono\nallow ./deploy.sh ANY\n", "command path must be absolute or a bare name"},
		{"sandbox nono\ndeny ../bin/tool ANY\n", "command path must be absolute or a bare name"},
		{"sandbox nono\nallow sub/run ANY\n", "command path must be absolute or a bare name"},
		{"allow git ANY HAS -c\n", "ANY and HAS may not appear in the same rule"},
		{"allow git ANY ANY\n", "at most one ANY per rule"},
		{"deny git HAS HAS\n", "at most one HAS per rule"},
		{"deny git {push,pull}\n", "non-literal token"},
		{"allow HAS -c\n", "HAS needs a command before it"},
		{"allow git HAS -c status\n", "HAS must be followed by exactly one token"},
		{"allow STDIN\n", "STDIN needs a command after it"},
		{"allow git STDIN ANY\n", "STDIN must be the first token"},
	} {
		f.WriteTier(true, c.rules)
		f.denies(c.want)
	}
	f.WriteTier(true, "sandbox nono\n")
	testenv.Swap(t, &Euid, func() int { return 0 })
	f.denies("non-root")
}

func TestLoadConfigDeniesBadDefault(t *testing.T) {
	const global = "sandbox dangerously-none\nallow ls ANY\n"
	f := newFixture(t).install(global, "")
	for _, c := range []struct{ project, want string }{
		{"default allow\n", "default must be deny: default allow"},
		{"default ask\n", "default must be deny: default ask"},
		{"default\n", "default must be deny: default"},
		{"default deny deny\n", "default must be deny: default deny deny"},
		{"default deny\ndefault deny\n", "duplicate default: default deny"},
		{"default deny\nallow git log\ndefault deny\n", "directive after rules: default deny"},
		{"deny rm ANY\ndefault deny\n", "directive after rules: default deny"},
	} {
		f.WriteTier(false, c.project)
		f.denies(c.want)
	}
	f.WriteTier(false, "")
	f.loads()
	for _, line := range []string{"default deny", "default ask"} {
		f.WriteTier(true, "sandbox dangerously-none\n"+line+"\n")
		f.denies("default belongs in the project's .shizo, not in the global tier: " + line)
	}
}

func TestLoadConfigUnreadableProjectRules(t *testing.T) {
	f := newFixture(t).install("sandbox dangerously-none\n", "")
	f.loads()
	testenv.WriteFile(t, f.tier(false).Abs, "file", "")
	f.denies("project rules unreadable")
}

func TestTrailingComment(t *testing.T) {
	cases := []struct {
		line string
		want []string
	}{
		{"allow ls ANY # read", []string{"allow", "ls", ""}},
		{"allow git status # note", []string{"allow", "git", "status"}},
		{"allow tool a#b", []string{"allow", "tool", "a#b"}},
		{"allow tool '#'", []string{"allow", "tool", "#"}},
	}
	for _, c := range cases {
		toks, err := ParseRuleWords(c.line)
		if err != nil {
			t.Fatalf("%q: %v", c.line, err)
		}
		if len(toks) != len(c.want) {
			t.Fatalf("%q: got %d tokens %+v, want %v", c.line, len(toks), toks, c.want)
		}
		for i, w := range c.want {
			if toks[i].Text != w {
				t.Errorf("%q: token %d = %q, want %q", c.line, i, toks[i].Text, w)
			}
		}
	}
}

func TestProjectTrustRootBaseDir(t *testing.T) {
	for _, line := range []string{"trust bin", "trust /bin"} {
		cfg, err := ParseTier(line, TierScope{true, trustGate(gateUnderCwd), "/"})
		if err != nil || len(cfg.Trusted) != 1 || cfg.Trusted[0] != "/bin" {
			t.Errorf("%s: %+v (%v), want /bin trusted", line, cfg, err)
		}
	}
}

func parseRules(t *testing.T, body string) *Config {
	t.Helper()
	cfg, err := ParseTier(body, TierScope{Project: true, Global: NewConfig()})
	if err != nil {
		t.Fatalf("%q: %s", body, err)
	}
	return cfg
}

func TestRuleReason(t *testing.T) {
	cases := []struct {
		line, text, reason string
		tokens             int
	}{
		{`deny git push ANY`, `deny git push ANY`, ``, 3},
		{`deny git push ANY reason "ask first"`, `deny git push ANY`, `ask first`, 3},
		{`deny git reset HAS --hard   reason   'use "git stash"'`, `deny git reset HAS --hard`, `use "git stash"`, 4},
		{`deny STDIN bash reason "x" # note`, `deny STDIN bash`, `x`, 1},
		{`ask tool "é ü" reason "naïve — \"quoted\" \$HOME \\ don't # no comment"`, `ask tool "é ü"`, `naïve — "quoted" $HOME \ don't # no comment`, 2},
		{"deny tool\ta\r reason \"x\"", "deny tool\ta", `x`, 2},
		{`deny tool HAS 'reason' reason "x"`, `deny tool HAS 'reason'`, `x`, 3},
		{`deny tool 'reason' "text"`, `deny tool 'reason' "text"`, ``, 3},
		{`deny tool "reason"`, `deny tool "reason"`, ``, 2},
		{`deny 'reason' ANY`, `deny 'reason' ANY`, ``, 2},
		{`deny tool --reason x`, `deny tool --reason x`, ``, 3},
	}
	for _, c := range cases {
		cfg := parseRules(t, c.line)
		r := append(cfg.Rules[VerbDeny], cfg.Rules[VerbAsk]...)[0]
		if r.Raw != c.line || r.Text != c.text || r.Reason != c.reason || len(r.Tokens) != c.tokens {
			t.Errorf("%q: text %q, reason %q, %d tokens; want %q, %q, %d", c.line, r.Text, r.Reason, len(r.Tokens), c.text, c.reason, c.tokens)
		}
	}
}

func TestBadReasonDenyAll(t *testing.T) {
	const good = "sandbox dangerously-none\nallow git status ANY\n"
	for _, line := range []string{
		`deny tool ANY reason`,
		`deny tool ANY reason # "text"`,
		`deny tool ANY reason ""`,
		`deny tool ANY reason '  '`,
		`deny tool ANY reason text`,
		`deny tool ANY reason te"xt"`,
		`deny tool ANY reason "a"'b'`,
		`deny tool ANY reason"a"`,
		`deny tool reason'a'`,
		`deny tool ANY reason"a"'b'`,
		`deny tool ANY reason"a"b`,
		`deny tool ANY reason$'a'`,
		`deny tool ANY reason "a" b`,
		`deny tool ANY reason "a" "b"`,
		`deny tool ANY reason "a" reason "b"`,
		`deny tool ANY reason reason "a"`,
		`deny tool reason "a" ANY`,
		`deny tool reason "a" HAS -x`,
		`deny tool HAS reason "a"`,
		`deny reason "a"`,
		`deny reason ANY`,
		`deny STDIN reason "a"`,
		`deny tool ANY reason "$x"`,
		`deny tool ANY reason "$(x)"`,
		"deny tool ANY reason \"`x`\"",
		`deny tool ANY reason $'a'`,
		`deny tool ANY reason $"a"`,
		`deny tool ANY reason "a`,
		"deny tool ANY reason \"a\x1b[2Kb\"",
		"deny tool ANY reason \"a\rb\"",
		"deny tool ANY reason \"a\u202eb\"",
		"deny tool ANY reason \"a\u2028b\"",
		"deny tool ANY reason \"a\x9bb\"",
		`allow tool ANY reason "a"`,
		`allow tool reason`,
		`allow tool reason x`,
		`ask tool ANY reason text`,
	} {
		_, err := ParseTier(good+line+"\n", TierScope{})
		if err == nil {
			t.Fatalf("%q: no error", line)
		}
		f := newFixture(t).install(good, "")
		f.loads()
		f.WriteTier(false, line+"\n")
		f.denies(err.Error())
		f.WriteTier(false, "")
		f.loads()
		f.WriteTier(true, good+line+"\n")
		f.denies(err.Error())
		if strings.ContainsAny(err.Error(), "\x1b\r\x9b\u202e\u2028") && !strings.Contains(err.Error(), "malformed") {
			t.Errorf("%q: message %q is not printable", line, err.Error())
		}
	}
}

func TestReasonWordInDirective(t *testing.T) {
	cfg, err := ParseTier("trust reason\n", TierScope{true, trustGate(gateUnderCwd), "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Trusted) != 1 || cfg.Trusted[0] != "/repo/reason" {
		t.Errorf("trusted = %q, want /repo/reason (ignored: %+v)", cfg.Trusted, cfg.Ignored)
	}
}

func TestProjectTierSizeLimit(t *testing.T) {
	const rule = "allow ls ANY\n"
	fits := rule + strings.Repeat("#", maxProjectTier-len(rule))
	f := newFixture(t).install("sandbox nono\n", fits)
	f.loads()
	f.WriteTier(false, fits+"#")
	const reason = "project rules are larger than 256 KiB"
	f.denies(reason)
}

func TestRootDeniedUnderNono(t *testing.T) {
	for _, c := range []struct {
		euid int
		mode string
		deny bool
	}{{0, "nono", true}, {0, "dangerously-none", false}, {1000, "nono", false}} {
		if err := RootBlocksNono(c.euid, c.mode); (err != nil) != c.deny {
			t.Errorf("euid %d under %s: %v, want a deny: %v", c.euid, c.mode, err, c.deny)
		}
	}
}

func TestLoadPolicyNeedsAbsoluteProjectDir(t *testing.T) {
	f := newFixture(t).install("sandbox dangerously-none\n", "")
	for _, dir := range []string{"", ".", "sub"} {
		got, logs := Decide("echo", f.Proj, LoadPolicy(f.Root, dir), f.env)
		if got.Kind != KindDeny || !strings.Contains(got.Reason, "project directory is missing or not absolute") || logs != nil {
			t.Errorf("%q: %+v", dir, got)
		}
	}
}

func TestSkipLine(t *testing.T) {
	for line, want := range map[string]bool{"": true, " \t": true, "# x": true, "  # x": true, "allow a # x": false} {
		if got := SkipLine(line); got != want {
			t.Errorf("%q: %v", line, got)
		}
	}
}
