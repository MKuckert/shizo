package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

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

func TestRunAttestRejectsMalformedRules(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	writeFile(t, root, "global/rules", "wat is this\n")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--global"}, &out, &errb); rc != 1 {
		t.Errorf("attest --global on malformed rules: rc=%d", rc)
	}
}

func TestRunAttestProjectTrustHonored(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "project-trust under-cwd\nsandbox nono\nallow git status ANY\n"
	g := writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)

	projDir := t.TempDir()
	projBody := "trust node_modules/.bin\n"
	proj := writeFile(t, projDir, ".shizo", projBody)
	var out, errb bytes.Buffer
	if rc := runAttest([]string{proj}, &out, &errb); rc != 0 {
		t.Fatalf("runAttest: rc=%d %s", rc, errb.String())
	}
	abs, _ := filepath.Abs(proj)
	recData, err := os.ReadFile(projectAttestPath(root, abs))
	if err != nil {
		t.Fatal(err)
	}
	want := "trust " + strconv.Quote(filepath.Join(projDir, "node_modules", ".bin"))
	if !strings.Contains(string(recData), want) {
		t.Errorf("record should attest the honored trust line %q:\n%s", want, recData)
	}
	cfg := loadConfig(g, proj, installRoot())
	if cfg.denyAll {
		t.Fatal(cfg.denyReason)
	}
	if len(cfg.trusted) != 1 || cfg.trusted[0] != filepath.Join(projDir, "node_modules", ".bin") {
		t.Errorf("trusted = %+v", cfg.trusted)
	}
}

func TestRunAttestProjectTrustGateOff(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root) // no global/rules -> gate off
	projDir := t.TempDir()
	projBody := "trust node_modules/.bin\n"
	proj := writeFile(t, projDir, ".shizo", projBody)
	var out, errb bytes.Buffer
	if rc := runAttest([]string{proj}, &out, &errb); rc != 0 {
		t.Fatalf("runAttest: rc=%d %s", rc, errb.String())
	}
	abs, _ := filepath.Abs(proj)
	recData, err := os.ReadFile(projectAttestPath(root, abs))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recData), "trust ") {
		t.Errorf("gate off: record must not attest the trust line:\n%s", recData)
	}
}

func TestRunAttestRelativeProjectFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "project-trust under-cwd\nsandbox nono\nallow git status ANY\n"
	g := writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)

	projDir := t.TempDir()
	projBody := "trust node_modules/.bin\n"
	writeFile(t, projDir, ".shizo", projBody)

	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(projDir); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := runAttest([]string{".shizo"}, &out, &errb); rc != 0 {
		t.Fatalf("runAttest relative: rc=%d %s", rc, errb.String())
	}
	recData, err := os.ReadFile(projectAttestPath(root, filepath.Join(projDir, ".shizo")))
	if err != nil {
		t.Fatal(err)
	}
	want := "trust " + strconv.Quote(filepath.Join(projDir, "node_modules", ".bin"))
	if !strings.Contains(string(recData), want) {
		t.Errorf("record should attest the honored trust line %q:\n%s", want, recData)
	}
	cfg := loadConfig(g, filepath.Join(projDir, ".shizo"), installRoot())
	if cfg.denyAll {
		t.Fatal(cfg.denyReason)
	}
}
