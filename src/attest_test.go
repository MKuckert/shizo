package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// attestGlobal points SHIZO_DIR at root and writes a passing
// attestation record for global tier content, so loadConfig's attestation
// check succeeds for fixtures/tests that aren't exercising attestation itself.
func attestGlobal(t *testing.T, root, content string) {
	t.Helper()
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "") // probe is sandbox-only; most tests aren't
	norm, reason, ok := normalizeTier(content, false)
	if !ok {
		t.Fatalf("attestGlobal: fixture content failed to normalize: %s", reason)
	}
	rec := map[string]string{
		"schema": attestSchema, "tier": "global", "norm-version": normVersion,
		"rules-hash":      hashCanonical(norm.canonical),
		"normalized-path": normalizedPath(os.Getenv("PATH"), norm.trusted),
	}
	if err := writeAttestRecord(globalAttestPath(root), rec, norm.canonical); err != nil {
		t.Fatalf("attestGlobal: %s", err)
	}
}

// attestProject writes a passing attestation record for a project tier at
// path, under root's attestation store.
func attestProject(t *testing.T, root, path, content string) {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("attestProject: %s", err)
	}
	norm, reason, ok := normalizeTier(content, true)
	if !ok {
		t.Fatalf("attestProject: fixture content failed to normalize: %s", reason)
	}
	rec := map[string]string{
		"schema": attestSchema, "tier": "project", "norm-version": normVersion,
		"rules-hash": hashCanonical(norm.canonical),
	}
	if err := writeAttestRecord(projectAttestPath(root, abs), rec, norm.canonical); err != nil {
		t.Fatalf("attestProject: %s", err)
	}
}

// --- normalization: determinism, comment/whitespace/order invariance ---

func TestNormalizeTierDeterministic(t *testing.T) {
	a := "sandbox nono\ntrust /bin\ntrust /usr/bin\nallow git status ANY\ndeny git push ANY\n"
	b := "# reordered, commented, re-spaced — must hash the same\n" +
		"sandbox   nono\n\n# trust dirs, reversed order\ntrust /usr/bin\ntrust /bin\n" +
		"deny git push ANY\nallow git status ANY\n"

	na, reason, ok := normalizeTier(a, false)
	if !ok {
		t.Fatalf("a: %s", reason)
	}
	nb, reason, ok := normalizeTier(b, false)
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
	if _, _, ok := normalizeTier("wat is this\n", false); ok {
		t.Error("malformed line should fail to normalize")
	}
	if _, _, ok := normalizeTier("allow git status ANY\n", false); ok {
		t.Error("global tier missing sandbox should fail to normalize")
	}
}

func TestNormalizeTierRuleChangeAltersHash(t *testing.T) {
	na, _, _ := normalizeTier("sandbox nono\nallow git status ANY\n", false)
	nb, _, _ := normalizeTier("sandbox nono\nallow git status HAS -s\n", false)
	if hashCanonical(na.canonical) == hashCanonical(nb.canonical) {
		t.Error("a real rule change must change the hash")
	}
}

// Token-boundary changes must alter the hash: `allow foo 'a b'` (one quoted
// arg) and `allow foo a b` (two args) are different match rules and must not
// collide, or a tamper could rewrite one as the other undetected.
func TestNormalizeTierTokenBoundaryInjective(t *testing.T) {
	na, r1, ok1 := normalizeTier("sandbox nono\nallow foo 'a b'\n", false)
	nb, r2, ok2 := normalizeTier("sandbox nono\nallow foo a b\n", false)
	if !ok1 || !ok2 {
		t.Fatalf("normalize failed: %s / %s", r1, r2)
	}
	if hashCanonical(na.canonical) == hashCanonical(nb.canonical) {
		t.Errorf("token-boundary change collided: %q == %q", na.canonical, nb.canonical)
	}
	// A literal argument spelled ANY must not collide with the ANY keyword.
	nc, _, _ := normalizeTier("sandbox nono\nallow foo 'ANY'\n", false)
	nd, _, _ := normalizeTier("sandbox nono\nallow foo ANY\n", false)
	if hashCanonical(nc.canonical) == hashCanonical(nd.canonical) {
		t.Error("literal 'ANY' collided with the ANY keyword")
	}
}

// --- diff: attested vs current canonical lines ---

func TestDiffLines(t *testing.T) {
	cases := []struct {
		name     string
		old, new []string
		want     []string
	}{
		{"identical", []string{"a", "b"}, []string{"a", "b"}, nil},
		{"removed and added", []string{"a", "b", "c"}, []string{"a", "c", "d"}, []string{"- b", "+ d"}},
		{"replaced in place", []string{"a", "b", "c"}, []string{"a", "x", "c"}, []string{"- b", "+ x"}},
		{"from empty", nil, []string{"a", "b"}, []string{"+ a", "+ b"}},
		{"to empty", []string{"a"}, nil, []string{"- a"}},
		{"duplicate line dropped", []string{"a", "a"}, []string{"a"}, []string{"- a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := diffLines(c.old, c.new)
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestPrintDiffLinesColor(t *testing.T) {
	lines := []string{"- allow \"a\"", "+ allow \"b\""}
	var on, off bytes.Buffer
	printDiffLines(&on, colorer{enabled: true}, lines)
	printDiffLines(&off, colorer{}, lines)
	if want := "\033[31m- allow \"a\"\033[0m\n\033[32m+ allow \"b\"\033[0m\n"; on.String() != want {
		t.Errorf("colored: got %q, want %q", on.String(), want)
	}
	if want := "- allow \"a\"\n+ allow \"b\"\n"; off.String() != want {
		t.Errorf("plain: got %q, want %q", off.String(), want)
	}
}

// --- record round-trip ---

func TestAttestRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.attest")
	fields := map[string]string{
		"schema": attestSchema, "tier": "global", "norm-version": normVersion,
		"rules-path": "/repo/.shizo", "rules-hash": "sha256:deadbeef",
		"attested-at": "2026-09-09T12:34:56Z", "attested-by": "me@host",
		"normalized-path": "/usr/bin:/bin",
	}
	if err := writeAttestRecord(path, fields, "allow git status ANY"); err != nil {
		t.Fatal(err)
	}
	got, err := readAttestRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if got[k] != v {
			t.Errorf("field %q: got %q, want %q", k, got[k], v)
		}
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "\nrules\nallow git status ANY\n") {
		t.Errorf("advisory rules block missing from record:\n%s", data)
	}
}

// --- loadConfig integration: the attestation verdict ---

func TestLoadConfigDeniesWithoutAttestation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SHIZO_DIR", dir) // no attestations/ written
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	cfg := loadConfig(g, "", installRoot())
	if !cfg.denyAll {
		t.Fatal("unattested global rules must deny all")
	}
}

func TestLoadConfigDeniesOnHashMismatch(t *testing.T) {
	dir := t.TempDir()
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	// tamper after attesting
	writeFile(t, dir, "rules", body+"allow git push ANY\n")
	if cfg := loadConfig(g, "", installRoot()); !cfg.denyAll {
		t.Fatal("global rules changed since attestation must deny all")
	}
}

func TestLoadConfigDeniesOnNormVersionBump(t *testing.T) {
	dir := t.TempDir()
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	rec, err := readAttestRecord(globalAttestPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	rec["norm-version"] = "999"
	if err := writeAttestRecord(globalAttestPath(dir), rec, ""); err != nil {
		t.Fatal(err)
	}
	if cfg := loadConfig(g, "", installRoot()); !cfg.denyAll {
		t.Fatal("norm-version mismatch must deny all, not silently pass")
	}
}

func TestLoadConfigDeniesOnMissingProjectAttestation(t *testing.T) {
	dir := t.TempDir()
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	projDir := t.TempDir()
	proj := writeFile(t, projDir, ".shizo", "deny git push ANY\n") // tightening-only, unattested
	if cfg := loadConfig(g, proj, installRoot()); !cfg.denyAll {
		t.Fatal("an unattested project tier must deny all, even though it only tightens")
	}
}

func TestLoadConfigDeniesOnProjectHashMismatch(t *testing.T) {
	dir := t.TempDir()
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	projDir := t.TempDir()
	projBody := "deny git push ANY\n"
	proj := writeFile(t, projDir, ".shizo", projBody)
	attestProject(t, dir, proj, projBody)
	writeFile(t, projDir, ".shizo", projBody+"allow rm ANY\n") // tamper after attesting
	if cfg := loadConfig(g, proj, installRoot()); !cfg.denyAll {
		t.Fatal("project rules changed since attestation must deny all")
	}
}

func TestLoadConfigNoProjectFileSkipsProjectCheck(t *testing.T) {
	dir := t.TempDir()
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	if cfg := loadConfig(g, filepath.Join(t.TempDir(), ".shizo"), installRoot()); cfg.denyAll {
		t.Fatalf("an absent project tier needs no attestation: %s", cfg.denyReason)
	}
}

func TestLoadConfigDeniesOnPathDrift(t *testing.T) {
	dir := t.TempDir()
	bin := t.TempDir()
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	t.Setenv("PATH", bin)
	attestGlobal(t, dir, body)
	if cfg := loadConfig(g, "", installRoot()); cfg.denyAll {
		t.Fatalf("should pass right after attesting: %s", cfg.denyReason)
	}
	// PATH no longer includes the attested trust dir.
	t.Setenv("PATH", t.TempDir())
	if cfg := loadConfig(g, "", installRoot()); !cfg.denyAll {
		t.Fatal("PATH drift relative to the attested trust-dir snapshot must deny all")
	}
}

// --- the `attest` CLI subcommand ---

func TestRunAttestGlobalThenLoadConfigTrusts(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("NONO_CAP_FILE", "")
	t.Setenv("PATH", bin)
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)

	var out, errb bytes.Buffer
	rc := runAttest([]string{"--global"}, &out, &errb)
	if rc != 0 {
		t.Fatalf("attest --global: rc=%d err=%s", rc, errb.String())
	}
	if cfg := loadConfig(globalRulesPath(), "", installRoot()); cfg.denyAll {
		t.Fatalf("global attested via CLI should be trusted: %s", cfg.denyReason)
	}
}

func TestRunAttestProjectThenLoadConfigTrusts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "sandbox nono\nallow git status ANY\n"
	g := writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)

	projDir := t.TempDir()
	proj := writeFile(t, projDir, ".shizo", "deny git push ANY\n")

	var out, errb bytes.Buffer
	rc := runAttest([]string{proj}, &out, &errb)
	if rc != 0 {
		t.Fatalf("attest project: rc=%d err=%s", rc, errb.String())
	}
	if cfg := loadConfig(g, proj, installRoot()); cfg.denyAll {
		t.Fatalf("project attested via CLI should be trusted: %s", cfg.denyReason)
	}
}

func TestDangerouslyNoneSkipsAttestation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SHIZO_DIR", dir)
	t.Setenv("NONO_CAP_FILE", "")
	body := "sandbox dangerously-none\nallow git status ANY\n"
	g := writeFile(t, dir, "rules", body)
	// No attestation written — dangerously-none should skip the check entirely.
	cfg := loadConfig(g, "", installRoot())
	if cfg.denyAll {
		t.Fatalf("dangerously-none should skip attestation: %s", cfg.denyReason)
	}
	if cfg.sandboxMode != "dangerously-none" {
		t.Error("sandboxMode should be dangerously-none")
	}
}

func TestRunAttestInsideSandboxRefuses(t *testing.T) {
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--global"}, &out, &errb); rc != 1 {
		t.Errorf("attest inside sandbox: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "must be run outside the sandbox") {
		t.Errorf("missing sandbox hint: %q", errb.String())
	}
}

// --- `attest --diff` ---

func TestRunAttestDiffProject(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	projDir := t.TempDir()
	body := "deny git push ANY\nallow git status ANY\n"
	proj := writeFile(t, projDir, ".shizo", body)
	attestProject(t, root, proj, body)

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 0 {
		t.Fatalf("unchanged tier: rc=%d out=%s err=%s", rc, out.String(), errb.String())
	}

	writeFile(t, projDir, ".shizo", "deny git push ANY\nallow rm ANY\n")
	out.Reset()
	errb.Reset()
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("changed tier: rc=%d, want 1; err=%s", rc, errb.String())
	}
	want := "- allow \"git\" \"status\" ANY\n+ allow \"rm\" ANY\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("diff output:\n%s\nwant suffix:\n%s", out.String(), want)
	}
}

func TestRunAttestDiffMissingRecord(t *testing.T) {
	t.Setenv("SHIZO_DIR", t.TempDir())
	proj := writeFile(t, t.TempDir(), ".shizo", "deny git push ANY\n")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("unattested tier: rc=%d, want 1", rc)
	}
	if !strings.Contains(out.String(), "no attestation record") ||
		!strings.HasSuffix(out.String(), "+ deny \"git\" \"push\" ANY\n") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}

// Runs in-sandbox (it only reads) and reports trusted-PATH drift like loadConfig.
func TestRunAttestDiffGlobalPathDrift(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", "--global"}, &out, &errb); rc != 0 {
		t.Fatalf("freshly attested: rc=%d out=%s err=%s", rc, out.String(), errb.String())
	}

	t.Setenv("PATH", "")
	out.Reset()
	errb.Reset()
	if rc := runAttest([]string{"--diff", "--global"}, &out, &errb); rc != 1 {
		t.Fatalf("PATH drift: rc=%d, want 1", rc)
	}
	if want := "- PATH " + bin + "\n+ PATH \n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("diff output:\n%s\nwant suffix:\n%s", out.String(), want)
	}
}

// The verdict trusts the hash, not the advisory block: an edited block must
// not hide a rule change, and is flagged.
func TestRunAttestDiffTamperedRecordBlock(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	projDir := t.TempDir()
	body := "deny git push ANY\n"
	proj := writeFile(t, projDir, ".shizo", body)
	attestProject(t, root, proj, body)
	changed := "deny git push ANY\nallow rm ANY\n"
	writeFile(t, projDir, ".shizo", changed)
	// Rewrite the advisory block to the changed rules, keeping the old hash.
	abs, _ := filepath.Abs(proj)
	rec, _ := readAttestRecord(projectAttestPath(root, abs))
	norm, _, _ := normalizeTier(changed, true)
	if err := writeAttestRecord(projectAttestPath(root, abs), rec, norm.canonical); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("hash mismatch hidden by edited block: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "does not match its hash") {
		t.Errorf("missing tamper warning: %q", errb.String())
	}
}

// A record from an older normalization fails the check and says the diff may
// be format-only, rather than presenting every line as a rule change.
func TestRunAttestDiffStaleNormVersion(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "deny git push ANY\n"
	proj := writeFile(t, t.TempDir(), ".shizo", body)
	attestProject(t, root, proj, body)
	abs, _ := filepath.Abs(proj)
	rec, _ := readAttestRecord(projectAttestPath(root, abs))
	rec["norm-version"] = "1"
	if err := writeAttestRecord(projectAttestPath(root, abs), rec, "deny git push ANY"); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("stale norm-version: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "may differ only in format") {
		t.Errorf("missing format-only warning: %q", errb.String())
	}
}

func TestRunAttestDiffErrors(t *testing.T) {
	t.Setenv("SHIZO_DIR", t.TempDir())
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", filepath.Join(t.TempDir(), "missing")}, &out, &errb); rc != 2 {
		t.Errorf("unreadable FILE: rc=%d, want 2", rc)
	}
	bad := writeFile(t, t.TempDir(), ".shizo", "wat is this\n")
	if rc := runAttest([]string{"--diff", bad}, &out, &errb); rc != 2 {
		t.Errorf("malformed FILE: rc=%d, want 2", rc)
	}
}

func TestRunAttestRejectsMalformedRules(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	writeFile(t, root, "global/rules", "wat is this\n")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--global"}, &out, &errb); rc != 1 {
		t.Errorf("attest --global on malformed rules: rc=%d", rc)
	}
}
