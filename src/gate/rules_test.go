package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"shizo/src/testenv"
)

func summary(p *Policy) string {
	merged := Tier{Trusted: p.Trusted, ReturnMode: p.ReturnMode, SandboxMode: p.SandboxMode,
		projectTrust: gateOff, unmatchedVerb: p.unmatchedVerb, Rules: p.Rules}
	var out []string
	for _, l := range merged.Canonical() {
		switch l {
		case "returntype decision", "sandbox nono", "stdin ", "project-trust off":
		default:
			out = append(out, l)
		}
	}
	for _, l := range p.Ignored {
		out = append(out, "ignored: "+l)
	}
	return strings.Join(out, "\n")
}

func TestLoadPolicy(t *testing.T) {
	const under = "project-trust under-cwd\n"
	for _, c := range []struct{ name, global, project, want string }{
		{"defaults", "# global\nsandbox nono\n", "", ``},
		{"defaults spelled out", "returntype decision\nsandbox nono\nproject-trust off\n", "", ``},
		{"no project tier", "sandbox nono\ntrust /opt/bin\nallow git status ANY\ndeny git push ANY\n", "",
			`trust /opt/bin
allow "git" "status" ANY
deny "git" "push" ANY`},
		{"every directive", "returntype automode\nsandbox nono\nproject-trust under-cwd\nask rm HAS -rf\n", "",
			`returntype automode
ask "rm" HAS "-rf"`},
		{"dangerously-none", "sandbox dangerously-none\n", "", `sandbox dangerously-none`},
		{"STDIN", "sandbox nono\nallow tool 'STDIN'\ndeny STDIN python3 ANY\n", "", `allow "tool" "STDIN"
deny STDIN "python3" ANY`},
		{"the project loosens nothing", "sandbox nono\nallow ls ANY\n",
			"trust /evil/bin\nsandbox dangerously-none\nreturntype automode\nproject-trust under-cwd\ndeny rm ANY\nallow git log\n",
			`allow "git" "log"
allow "ls" ANY
deny "rm" ANY
ignored: trust /evil/bin
ignored: sandbox dangerously-none
ignored: returntype automode
ignored: project-trust under-cwd`},
		{"default deny", "sandbox nono\nallow ls ANY\n", "# unattended\ndefault deny\nallow git log\n", `default deny
allow "git" "log"
allow "ls" ANY`},
		{"project trust needs the gate", "sandbox nono\n", "trust node_modules/.bin\n", `ignored: trust node_modules/.bin`},
		{"project trust, relative", under + "sandbox nono\n", "trust node_modules/.bin\n", `trust $PROJ/node_modules/.bin`},
		{"project trust, absolute", under + "sandbox nono\n", "trust $PROJ/node_modules/.bin\n", `trust $PROJ/node_modules/.bin`},
		{"project trust, project root", under + "sandbox nono\n", "trust .\n", `trust $PROJ`},
		{"project trust, outside", under + "sandbox nono\n",
			"trust /tmp/evil\ntrust ../sibling/bin\ntrust node_modules/.bin/../../../evil\ntrust $PROJ/../evil\ntrust ''\n",
			`ignored: trust /tmp/evil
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

func TestLoadPolicyRelativeProjectPath(t *testing.T) {
	f := newFixture(t).install("project-trust under-cwd\nsandbox nono\n", "trust bin\n")
	policy := loadPolicy(GlobalRulesPath(), ".shizo", f.Root)
	if want := filepath.Join(f.Proj, "bin"); policy.denyAll || len(policy.Trusted) != 1 || policy.Trusted[0] != want {
		t.Errorf("trusted = %q (%s), want %s", policy.Trusted, policy.denyReason, want)
	}
}

func TestMergeLeavesTiersAlone(t *testing.T) {
	parse := func(rules string, sc TierScope) *Tier {
		t.Helper()
		tier, err := ParseTier(rules, sc)
		if err != nil {
			t.Fatal(err)
		}
		return tier
	}
	const rules = "sandbox nono\ntrust /a\ntrust /b\ntrust /c\nallow ls\ndeny npm ANY\ndeny git push\ndeny rm\n"
	global := parse(rules, TierScope{})
	project := parse("allow npm test\ndeny curl ANY\n", ProjectScope(global, "/p/.shizo"))
	merged := Merge(global, project)
	if deny := merged.Rules[VerbDeny]; len(deny) != 4 || len(deny[0].OverriddenBy) != 1 || deny[1].OverriddenBy != nil {
		t.Errorf("merged deny rules: %+v", deny)
	}
	if !reflect.DeepEqual(global, parse(rules, TierScope{})) {
		t.Errorf("Merge changed the global tier: %+v", global)
	}
	if alone := Merge(global, nil); len(alone.Rules[VerbDeny]) != 3 || alone.unmatchedVerb != "" {
		t.Errorf("without a project tier: %+v", alone)
	}
}

func TestLoadPolicyDeniesBadRules(t *testing.T) {
	f := newFixture(t)
	f.denies("global rules unreadable")
	for _, c := range []struct{ rules, want string }{
		{"allow ls ANY\n", "must declare a sandbox directive"},
		{"wat is this\n", "unknown directive"},
		{"returntype wat\n", "must be decision or automode"},
		{"returntype decision\nreturntype automode\n", "duplicate returntype"},
		{"sandbox wat\n", "must be nono or dangerously-none"},
		{"sandbox nono\nsandbox dangerously-none\n", "duplicate sandbox"},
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
	testenv.Swap(t, &euid, func() int { return 0 })
	f.denies("non-root")
}

func TestLoadPolicyDeniesBadDefault(t *testing.T) {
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

func TestLoadPolicyDeniesRemovedStdinDirective(t *testing.T) {
	const global = "sandbox dangerously-none\n"
	for _, line := range []string{"stdin allow", "stdin ask", "stdin deny"} {
		f := newFixture(t).install(global, "")
		f.WriteTier(true, line+"\n"+global)
		f.denies("unknown directive: " + line)
		f.WriteTier(true, global)
		f.loads()
		f.WriteTier(false, line+"\n")
		f.denies("unknown directive: " + line)
	}
}

func TestLoadPolicyUnreadableProjectRules(t *testing.T) {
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
		toks, err := parseRuleWords(c.line)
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

func TestReusedParserKeepsNoStateBetweenLines(t *testing.T) {
	lines := []string{
		"deny git push ANY reason \"ask first\"", "allow git status # note", "allow tool 'a b'\\''c' a#b",
		"allow tool `", "allow tool 'open", "allow tool \"${x", "allow tool $(cat <<E", "allow tool $([[ a =~ (",
		"allow tool $(declare a[", "allow tool $x ANY", "allow tool a[1]", "allow tool }", "allow tool <in",
	}
	parser := syntax.NewParser()
	for _, before := range lines {
		for _, line := range lines {
			parseRuleWordsWith(parser, before)
			got, gotErr := parseRuleWordsWith(parser, line)
			want, wantErr := parseRuleWords(line)
			if !reflect.DeepEqual(got, want) || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
				t.Errorf("%q after %q: got %+v (%v), want %+v (%v)", line, before, got, gotErr, want, wantErr)
			}
		}
	}
}

func TestProjectTrustRootBaseDir(t *testing.T) {
	for _, line := range []string{"trust bin", "trust /bin"} {
		tier, err := ParseTier(line, TierScope{true, trustGate(gateUnderCwd), "/"})
		if err != nil || len(tier.Trusted) != 1 || tier.Trusted[0] != "/bin" {
			t.Errorf("%s: %+v (%v), want /bin trusted", line, tier, err)
		}
	}
}

func parseRules(t *testing.T, body string) *Tier {
	t.Helper()
	tier, err := ParseTier(body, TierScope{Project: true, Global: newTier()})
	if err != nil {
		t.Fatalf("%q: %s", body, err)
	}
	return tier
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
		tier := parseRules(t, c.line)
		r := append(tier.Rules[VerbDeny], tier.Rules[VerbAsk]...)[0]
		if r.Raw != c.line || r.Text != c.text || r.Reason != c.reason || len(r.Tokens) != c.tokens {
			t.Errorf("%q: text %q, reason %q, %d tokens; want %q, %q, %d", c.line, r.Text, r.Reason, len(r.Tokens), c.text, c.reason, c.tokens)
		}
	}
}

func TestBadReasonDenyAll(t *testing.T) {
	const good = "sandbox dangerously-none\nallow git status ANY\n"
	for _, line := range testenv.MalformedReasonRules {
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
	tier, err := ParseTier("trust reason\n", TierScope{true, trustGate(gateUnderCwd), "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tier.Trusted) != 1 || tier.Trusted[0] != "/repo/reason" {
		t.Errorf("trusted = %q, want /repo/reason (ignored: %+v)", tier.Trusted, tier.Ignored)
	}
}

func TestParseLines(t *testing.T) {
	tier, lines, err := ParseLines("# c\nsandbox nono\n\n  trust /a  \nfoo\ntrust /b\nallow\nallow ls\n", TierScope{})
	want := []string{"2 sandbox nono  ", "4 trust /a /a ", "5 foo  unknown directive: foo", "6 trust /b /b ",
		"7 allow  rule needs at least one token: allow", "8 allow ls  "}
	var got []string
	for _, l := range lines {
		msg := ""
		if l.Err != nil {
			msg = l.Err.Error()
		}
		got = append(got, fmt.Sprintf("%d %s %s %s", l.No, l.Text, l.Trust, msg))
	}
	if err != nil || !slices.Equal(got, want) || len(tier.Rules[VerbAllow]) != 1 || tier.Rules[VerbAllow][0].Project {
		t.Errorf("got  %q, %v\nwant %q", got, err, want)
	}
	if _, _, err := ParseLines("allow ls\n", TierScope{}); err != ErrNoSandbox {
		t.Errorf("no sandbox directive: %v", err)
	}
	if project := parseRules(t, "allow ls\n"); !project.Rules[VerbAllow][0].Project || project.Name() != "project" {
		t.Errorf("project rule: %+v", project)
	}
}

func TestParseTierStopsAtTheFirstError(t *testing.T) {
	global, err := ParseTier("sandbox nono\ndeny npm ANY\n", TierScope{})
	if err != nil {
		t.Fatal(err)
	}
	const rules = "bogus\nallow npm test\nworse\n"
	sc := ProjectScope(global, "/p/.shizo")
	if tier, lines, _ := parseLines(rules, sc, true); len(lines) != 1 || len(tier.overrides) != 0 {
		t.Errorf("read on after the error: %+v, overrides %v", lines, tier.overrides)
	}
	if tier, lines, _ := ParseLines(rules, sc); len(lines) != 3 || len(tier.overrides) != 1 {
		t.Errorf("not every line: %+v, overrides %v", lines, tier.overrides)
	}
	if tier, err := ParseTier(rules, sc); tier != nil || err == nil || err.Error() != "unknown directive: bogus" {
		t.Errorf("got %+v, %v", tier, err)
	}
}

func TestParseRule(t *testing.T) {
	r, toks, err := ParseRule(`deny git 'a b' reason "why"`)
	if err != nil || r.String() != "deny git 'a b'" || r.Reason != "why" || len(toks) != 5 || toks[2].Pos != 9 || toks[2].End != 14 {
		t.Errorf("%s, reason %q, %+v, %v", r, r.Reason, toks, err)
	}
	for line, want := range map[string]string{
		"allow 'x":     "malformed rule line: allow 'x (",
		"allow x$(y)":  "malformed rule line: allow x$(y) (non-literal token in rule)",
		"sandbox nono": "not an allow, ask, or deny rule: sandbox nono",
		"allow":        "rule needs at least one token: allow",
	} {
		if _, _, err := ParseRule(line); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %q", line, err, want)
		}
	}
}

func TestParseLinesRefusesLargeProjectTier(t *testing.T) {
	tier, lines, err := ParseLines(strings.Repeat("#", maxProjectTier+1), TierScope{Project: true, Global: newTier()})
	if tier != nil || lines != nil || err == nil {
		t.Errorf("got %+v, %+v, %v", tier, lines, err)
	}
	if _, _, err := ParseLines("sandbox nono\n"+strings.Repeat("#", maxProjectTier), TierScope{}); err != nil {
		t.Errorf("the limit is for project tiers only: %v", err)
	}
}

func TestLoadPolicyGivesUpInTime(t *testing.T) {
	f := newFixture(t).install("sandbox nono\nallow ls\n", "")
	f.loads()
	pipe := f.tier(false).Path
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	testenv.Swap(t, &loadLimit, 20*time.Millisecond)
	f.denies("loading the rules took longer than 20ms")
	w, err := os.OpenFile(pipe, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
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
		testenv.Swap(t, &euid, func() int { return c.euid })
		if err := rootBlocksNono(&Tier{SandboxMode: c.mode}); (err != nil) != c.deny {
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
