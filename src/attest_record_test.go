package main

import (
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
	norm, reason, ok := normalizeTier(content, tierScope{})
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
// path, under root's attestation store. gate is the global project-trust mode
// in effect; the fence base is path's own directory.
func attestProject(t *testing.T, root, path, content string, gate trustGate) {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("attestProject: %s", err)
	}
	norm, reason, ok := normalizeTier(content, projectScope(gate, abs))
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
	attestProject(t, dir, proj, projBody, "off")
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

func TestLoadConfigDeniesOnProjectTrustChange(t *testing.T) {
	dir := t.TempDir()
	body := "project-trust under-cwd\nsandbox nono\ndeny git push ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	projDir := t.TempDir()
	projBody := "deny rm ANY\n"
	proj := writeFile(t, projDir, ".shizo", projBody)
	attestProject(t, dir, proj, projBody, "under-cwd")
	if cfg := loadConfig(g, proj, installRoot()); cfg.denyAll {
		t.Fatal(cfg.denyReason)
	}
	// Attacker appends a within-cwd trust line to the attested project file.
	writeFile(t, projDir, ".shizo", projBody+"trust node_modules/.bin\n")
	if cfg := loadConfig(g, proj, installRoot()); !cfg.denyAll {
		t.Error("adding a project trust line must break attestation")
	}
}

func TestLoadConfigProjectTrustEscapeDoesNotFlipHash(t *testing.T) {
	dir := t.TempDir()
	body := "project-trust under-cwd\nsandbox nono\ndeny git push ANY\n"
	g := writeFile(t, dir, "rules", body)
	attestGlobal(t, dir, body)
	projDir := t.TempDir()
	projBody := "deny rm ANY\n"
	proj := writeFile(t, projDir, ".shizo", projBody)
	attestProject(t, dir, proj, projBody, "under-cwd")
	// An escaping trust line is ignored by the loader, so it hashes to nothing.
	writeFile(t, projDir, ".shizo", projBody+"trust /tmp/evil\n")
	if cfg := loadConfig(g, proj, installRoot()); cfg.denyAll {
		t.Errorf("an ignored (escaping) trust line must not break attestation: %s", cfg.denyReason)
	}
}

func TestProbeStoreReadOnly(t *testing.T) {
	skipIfRoot(t)

	// Writable store (overwrite existing record)
	dir := t.TempDir()
	writeFile(t, dir, "global.attest", "schema 1\n")
	ok, _ := probeStoreReadOnly(dir)
	if ok {
		t.Error("writable store with .attest file: should report not read-only")
	}

	// Writable store (create-only, no .attest files)
	empty := t.TempDir()
	ok, _ = probeStoreReadOnly(empty)
	if ok {
		t.Error("writable empty dir: should report not read-only via create check")
	}

	// Writable parent (attestations/ read-only but parent writable)
	root := t.TempDir()
	attestDir := filepath.Join(root, "attestations")
	os.MkdirAll(attestDir, 0o755)
	os.Chmod(attestDir, 0o555)
	t.Cleanup(func() { os.Chmod(attestDir, 0o755) })
	ok, detail := probeStoreReadOnly(attestDir)
	if ok {
		t.Errorf("writable parent: should fail, got detail=%q", detail)
	}
	if !strings.Contains(detail, "parent is writable") {
		t.Errorf("expected parent-writable detail, got %q", detail)
	}

	// Non-existent dir (fail-closed)
	ok, _ = probeStoreReadOnly(filepath.Join(t.TempDir(), "nope"))
	if ok {
		t.Error("non-existent dir: should fail closed")
	}

	// Fully read-only path
	roRoot := t.TempDir()
	roDir := filepath.Join(roRoot, "attestations")
	os.MkdirAll(roDir, 0o755)
	writeFile(t, roDir, "global.attest", "schema 1\n")
	os.Chmod(filepath.Join(roDir, "global.attest"), 0o444)
	os.Chmod(roDir, 0o555)
	os.Chmod(roRoot, 0o555)
	t.Cleanup(func() {
		os.Chmod(roRoot, 0o755)
		os.Chmod(roDir, 0o755)
		os.Chmod(filepath.Join(roDir, "global.attest"), 0o644)
	})
	ok, detail = probeStoreReadOnly(roDir)
	if !ok {
		t.Errorf("read-only path should pass, got detail=%q", detail)
	}
}

func TestHookDeniesWhenStoreWritable(t *testing.T) {
	skipIfRoot(t)
	root := t.TempDir()
	bin := t.TempDir()
	mkExe(t, bin, "git")
	body := "sandbox nono\ntrust " + bin + "\n" + "allow git status ANY\n"
	writeFile(t, root, "global/rules", body)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	attestGlobal(t, root, body)
	// Do NOT lock down — leave attestation store writable.
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	old := hookRootFn
	hookRootFn = func() string { return root }
	t.Cleanup(func() { hookRootFn = old })

	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 2 {
		t.Errorf("writable store should deny: rc=%d", rc)
	}
	if decisionOf(t, out) != "deny" {
		t.Errorf("writable store: decision=%s", decisionOf(t, out))
	}
}

// Editing only a reason voids the attestation, in either tier.
func TestReasonChangeInvalidatesAttestation(t *testing.T) {
	dir := t.TempDir()
	global := "sandbox nono\ndeny git push ANY reason \"ask first\"\n"
	project := "ask rm ANY reason \"check the path\"\n"
	g, p := writeFile(t, dir, "global/rules", global), writeFile(t, dir, "repo/.shizo", project)
	attestGlobal(t, dir, global)
	attestProject(t, dir, p, project, gateOff)
	if cfg := loadConfig(g, p, dir); cfg.denyAll {
		t.Fatalf("attested tiers: %s", cfg.denyReason)
	}
	for _, c := range []struct{ file, old, new, want string }{
		{"global/rules", global, strings.Replace(global, "ask first", "just do it", 1), "global rules changed"},
		{"global/rules", global, "sandbox nono\ndeny git push ANY\n", "global rules changed"},
		{"repo/.shizo", project, strings.Replace(project, "check", "ignore", 1), "project rules changed"},
	} {
		writeFile(t, dir, c.file, c.new)
		if cfg := loadConfig(g, p, dir); !cfg.denyAll || !strings.Contains(cfg.denyReason, c.want) {
			t.Errorf("%q: denyAll=%v (%s), want %q", c.new, cfg.denyAll, cfg.denyReason, c.want)
		}
		writeFile(t, dir, c.file, c.old)
	}
}
