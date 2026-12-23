package main

import "testing"

func TestNormalizeTierDeterministic(t *testing.T) {
	a := "sandbox nono\ntrust /bin\ntrust /usr/bin\nallow git status ANY\ndeny git push ANY\n"
	b := "# reordered, commented, re-spaced — must hash the same\n" +
		"sandbox   nono\n\n# trust dirs, reversed order\ntrust /usr/bin\ntrust /bin\n" +
		"deny git push ANY\nallow git status ANY\n"

	na, reason, ok := normalizeTier(a, tierScope{})
	if !ok {
		t.Fatalf("a: %s", reason)
	}
	nb, reason, ok := normalizeTier(b, tierScope{})
	if !ok {
		t.Fatalf("b: %s", reason)
	}
	if na.canonical != nb.canonical {
		t.Errorf("canonical forms differ:\na=%q\nb=%q", na.canonical, nb.canonical)
	}
	if hashCanonical(na.canonical) != hashCanonical(nb.canonical) {
		t.Error("hashes differ for cosmetically-different but semantically-identical tiers")
	}
}

func TestNormalizeTierRejectsMalformed(t *testing.T) {
	if _, _, ok := normalizeTier("wat is this\n", tierScope{}); ok {
		t.Error("malformed line should fail to normalize")
	}
	if _, _, ok := normalizeTier("allow git status ANY\n", tierScope{}); ok {
		t.Error("global tier missing sandbox should fail to normalize")
	}
}

func TestNormalizeTierRuleChangeAltersHash(t *testing.T) {
	na, _, _ := normalizeTier("sandbox nono\nallow git status ANY\n", tierScope{})
	nb, _, _ := normalizeTier("sandbox nono\nallow git status HAS -s\n", tierScope{})
	if hashCanonical(na.canonical) == hashCanonical(nb.canonical) {
		t.Error("a real rule change must change the hash")
	}
}

// Token-boundary changes must alter the hash: `allow foo 'a b'` (one quoted
// arg) and `allow foo a b` (two args) are different match rules and must not
// collide, or a tamper could rewrite one as the other undetected.
func TestNormalizeTierTokenBoundaryInjective(t *testing.T) {
	na, r1, ok1 := normalizeTier("sandbox nono\nallow foo 'a b'\n", tierScope{})
	nb, r2, ok2 := normalizeTier("sandbox nono\nallow foo a b\n", tierScope{})
	if !ok1 || !ok2 {
		t.Fatalf("normalize failed: %s / %s", r1, r2)
	}
	if hashCanonical(na.canonical) == hashCanonical(nb.canonical) {
		t.Errorf("token-boundary change collided: %q == %q", na.canonical, nb.canonical)
	}
	// A literal argument spelled ANY must not collide with the ANY keyword.
	nc, _, _ := normalizeTier("sandbox nono\nallow foo 'ANY'\n", tierScope{})
	nd, _, _ := normalizeTier("sandbox nono\nallow foo ANY\n", tierScope{})
	if hashCanonical(nc.canonical) == hashCanonical(nd.canonical) {
		t.Error("literal 'ANY' collided with the ANY keyword")
	}
}

func TestProjectTrustLineFlipsHash(t *testing.T) {
	base := "/repo"
	na, _, ok := normalizeTier("deny rm ANY\n", tierScope{true, "under-cwd", base})
	if !ok {
		t.Fatal("normalize a")
	}
	nb, _, ok := normalizeTier("deny rm ANY\ntrust node_modules/.bin\n", tierScope{true, "under-cwd", base})
	if !ok {
		t.Fatal("normalize b")
	}
	if hashCanonical(na.canonical) == hashCanonical(nb.canonical) {
		t.Error("an honored project trust line must change the canonical hash")
	}
	// Gate off: the same line is ignored, so it must not enter the hash.
	nc, _, ok := normalizeTier("deny rm ANY\ntrust node_modules/.bin\n", tierScope{true, "off", base})
	if !ok {
		t.Fatal("normalize c")
	}
	if hashCanonical(na.canonical) != hashCanonical(nc.canonical) {
		t.Error("an ignored (gate-off) trust line must not change the canonical hash")
	}
}

func TestGlobalProjectTrustFlipsHash(t *testing.T) {
	a, _, ok := normalizeTier("sandbox nono\nallow ls ANY\n", tierScope{})
	if !ok {
		t.Fatal("normalize a")
	}
	b, _, ok := normalizeTier("sandbox nono\nproject-trust under-cwd\nallow ls ANY\n", tierScope{})
	if !ok {
		t.Fatal("normalize b")
	}
	if hashCanonical(a.canonical) == hashCanonical(b.canonical) {
		t.Error("the project-trust mode must be part of the global canonical hash")
	}
}

func TestProjectTrustDuplicateTrustLinesStableHash(t *testing.T) {
	base := t.TempDir()
	one, _, ok1 := normalizeTier("trust node_modules/.bin\n", tierScope{true, "under-cwd", base})
	both, _, ok2 := normalizeTier("trust node_modules/.bin\ntrust ./node_modules/.bin\n", tierScope{true, "under-cwd", base})
	if !ok1 || !ok2 {
		t.Fatalf("normalize failed")
	}
	if one.canonical != both.canonical {
		t.Errorf("duplicate/equivalent-spelling trust lines must hash identically:\n%s\nvs\n%s", one.canonical, both.canonical)
	}
}

// Tiers without reasons keep the hash that existing records hold. The values
// were computed before rules could carry a reason; a change here voids every
// attestation and needs a new normVersion.
func TestHashWithoutReasonsPinned(t *testing.T) {
	cases := []struct {
		name, body string
		sc         tierScope
		want       string
	}{
		{"global", "returntype automode\nsandbox nono\nstdin ask\nproject-trust under-cwd\ntrust /usr/bin\ntrust /bin\n" +
			"allow git status ANY\nask STDIN bash HAS -c\ndeny git reset HAS --hard # note\ndeny tool 'ANY' 'reason' \"a b\"\n",
			tierScope{}, "sha256:d7d955b6cfb810e9084fc7d9cf948a95b7593b6b5083f252127fd38f2f8fbbb1"},
		{"project", "trust reason\ndeny git push ANY\nallow tool 'reason'\n",
			tierScope{true, gateUnderCwd, "/repo"}, "sha256:04a38b02dcf7574f4c53dd826cf4a0cd39a3064f4a2f49205271c9a64333b111"},
	}
	for _, c := range cases {
		n, reason, ok := normalizeTier(c.body, c.sc)
		if !ok {
			t.Fatalf("%s: %s", c.name, reason)
		}
		if got := hashCanonical(n.canonical); got != c.want {
			t.Errorf("%s: hash = %s, want %s\n%s", c.name, got, c.want, n.canonical)
		}
	}
}

// Every rule here is a different policy or tells the agent something else, so
// no two may share a canonical form.
func TestNormalizeTierReasonInjective(t *testing.T) {
	seen := map[string]string{}
	for _, line := range []string{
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
		n, reason, ok := normalizeTier(line, tierScope{project: true})
		if !ok {
			t.Fatalf("%q: %s", line, reason)
		}
		if other, dup := seen[n.canonical]; dup {
			t.Errorf("%q and %q share the canonical form %q", line, other, n.canonical)
		}
		seen[n.canonical] = line
	}
	a, _, _ := normalizeTier(`deny foo reason "it's"`, tierScope{project: true})
	b, _, _ := normalizeTier(`deny  "foo"   reason  "it's" # note`, tierScope{project: true})
	if a.canonical != b.canonical {
		t.Errorf("spacing, quoting, and comments must not change the form: %q vs %q", a.canonical, b.canonical)
	}
}
