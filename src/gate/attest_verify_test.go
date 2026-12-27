package gate

import (
	"slices"
	"strings"
	"testing"
)

func TestCanonicalForm(t *testing.T) {
	project := TierScope{true, trustGate(gateUnderCwd), "/repo"}
	closed := TierScope{true, newTier(), "/repo"}
	form := func(rules string, sc TierScope) string {
		t.Helper()
		tier, err := ParseTier(rules, sc)
		if err != nil {
			t.Fatalf("%q: %s", rules, err)
		}
		return strings.Join(tier.Canonical(), "\n")
	}
	for _, c := range []struct {
		name, a, b string
		sa, sb     TierScope
		same       bool
	}{
		{"order, comments, and spacing",
			"sandbox nono\ntrust /bin\ntrust /usr/bin\nallow git status ANY\ndeny git push ANY\n",
			"# reordered\nsandbox   nono\n\n# trust dirs\ntrust /usr/bin\ntrust /bin\ndeny git push ANY\nallow git status ANY\n",
			TierScope{}, TierScope{}, true},
		{"rule", "sandbox nono\nallow git status ANY\n", "sandbox nono\nallow git status HAS -s\n", TierScope{}, TierScope{}, false},
		{"project-trust", "sandbox nono\nallow ls ANY\n", "sandbox nono\nproject-trust under-cwd\nallow ls ANY\n", TierScope{}, TierScope{}, false},
		{"honored trust", "deny rm ANY\n", "deny rm ANY\ntrust node_modules/.bin\n", project, project, false},
		{"ignored trust", "deny rm ANY\n", "deny rm ANY\ntrust node_modules/.bin\n", project, closed, true},
		{"default deny", "deny rm ANY\n", "default deny\ndeny rm ANY\n", project, project, false},
		{"trust spelled twice", "trust node_modules/.bin\n", "trust node_modules/.bin\ntrust ./node_modules/.bin\n", project, project, true},
		{"quoting and comments", `deny foo reason "it's"`, `deny  "foo"   reason  "it's" # note`, project, project, true},
	} {
		if a, b := form(c.a, c.sa), form(c.b, c.sb); (a == b) != c.same {
			t.Errorf("%s: same = %v, want %v:\n%s\n--\n%s", c.name, a == b, c.same, a, b)
		}
	}

	seen := map[string]string{}
	for _, line := range []string{
		`allow foo 'a b'`,
		`allow foo a b`,
		`allow foo 'ANY'`,
		`allow foo ANY`,
		`deny foo`,
		`deny foo reason "x"`,
		`deny foo reason "y"`,
		`ask foo reason "x"`,
		`deny foo 'reason'`,
		`deny foo 'reason' x`,
		`deny foo 'reason' '"x"'`,
		`deny foo 'reason "x"'`,
		`deny foo 'reason' reason "x"`,
		`deny foo reason 'x" reason "y'`,
		`deny foo reason "reason x"`,
		`deny foo ANY reason "x"`,
		`deny foo 'ANY' reason "x"`,
	} {
		got := form(line, project)
		if other, dup := seen[got]; dup {
			t.Errorf("%q and %q share the canonical form %q", line, other, got)
		}
		seen[got] = line
	}
}

func TestHashWithoutReasonsPinned(t *testing.T) {
	cases := []struct {
		name, body string
		sc         TierScope
		want       string
	}{
		{"global", "returntype automode\nsandbox nono\nstdin ask\nproject-trust under-cwd\ntrust /usr/bin\ntrust /bin\n" +
			"allow git status ANY\nask STDIN bash HAS -c\ndeny git reset HAS --hard # note\ndeny tool 'ANY' 'reason' \"a b\"\n",
			TierScope{}, "sha256:d7d955b6cfb810e9084fc7d9cf948a95b7593b6b5083f252127fd38f2f8fbbb1"},
		{"project", "trust reason\ndeny git push ANY\nallow tool 'reason'\n",
			TierScope{true, trustGate(gateUnderCwd), "/repo"}, "sha256:04a38b02dcf7574f4c53dd826cf4a0cd39a3064f4a2f49205271c9a64333b111"},
		{"project with default deny", "default deny\ntrust reason\ndeny git push ANY\nallow tool 'reason'\n",
			TierScope{true, trustGate(gateUnderCwd), "/repo"}, "sha256:9db9e13b2fec8baccf29232a38d9df35b4f40f9c697820af12b84ab5705ba3a3"},
	}
	for _, c := range cases {
		tier, err := ParseTier(c.body, c.sc)
		if err != nil {
			t.Fatalf("%s: %s", c.name, err)
		}
		if got := hashCanonical(tier.Canonical()); got != c.want {
			t.Errorf("%s: hash = %s, want %s; a changed hash voids every attestation and needs a new normVersion\n%s", c.name, got, c.want, tier.Canonical())
		}
	}
}

func TestNormalizedPathKeepsTrustedDirectories(t *testing.T) {
	if got := normalizedPath("/usr/bin:/evil::/bin/:/usr/bin", []string{"/bin", "/usr/bin"}); got != "/usr/bin:/bin:/usr/bin" {
		t.Errorf("got %q", got)
	}
}

func TestParseAttestRecordRules(t *testing.T) {
	for content, want := range map[string][]string{
		"schema 1\nrules\na\n\nb\n": {"a", "", "b"},
		"schema 1\nrules\n\n":       nil,
		"schema 1\nrules\n":         nil,
		"schema 1\n":                nil,
	} {
		if got := parseAttestRecord(content); !slices.Equal(got.Rules, want) || got.Fields["schema"] != "1" {
			t.Errorf("%q: %+v, want rules %q", content, got, want)
		}
	}
}
