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
