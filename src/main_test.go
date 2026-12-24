package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupRun(t *testing.T, rulesBody string) string {
	t.Helper()
	root := t.TempDir()
	bin := t.TempDir()
	mkExe(t, bin, "git")
	// Root bypasses file permissions, so chmod-based lockdown can't simulate
	// a read-only attestation store (docs/ARCHITECTURE.md "Residual risks").
	sandbox := "sandbox nono"
	if euidFn() == 0 {
		sandbox = "sandbox dangerously-none"
	}
	body := sandbox + "\ntrust " + bin + "\n" + rulesBody
	writeFile(t, root, "global/rules", body)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_PROJECT_DIR", t.TempDir())
	attestGlobal(t, root, body)
	lockdownAttestDir(t, root)
	if euidFn() != 0 {
		t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	}
	old := hookRootFn
	hookRootFn = func() string { return root }
	t.Cleanup(func() { hookRootFn = old })
	return bin
}

func lockdownAttestDir(t *testing.T, root string) {
	t.Helper()
	attestDir := filepath.Join(root, "attestations")
	entries, _ := os.ReadDir(attestDir)
	for _, e := range entries {
		os.Chmod(filepath.Join(attestDir, e.Name()), 0o444)
	}
	os.Chmod(attestDir, 0o555)
	os.Chmod(root, 0o555)
	t.Cleanup(func() {
		os.Chmod(root, 0o755)
		os.Chmod(attestDir, 0o755)
		for _, e := range entries {
			os.Chmod(filepath.Join(attestDir, e.Name()), 0o644)
		}
	})
}

func runWithH(t *testing.T, h Harness, input string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	rc := runHarness(h, strings.NewReader(input), &out)
	return rc, out.String()
}

func runWith(t *testing.T, input string) (int, string) {
	return runWithH(t, claudeHarness{}, input)
}

func decisionOf(t *testing.T, body string) string {
	t.Helper()
	var obj struct {
		H struct {
			D string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("bad JSON %q: %v", body, err)
	}
	return obj.H.D
}

func TestRunMalformedInput(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	rc, out := runWith(t, "not json")
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("malformed input: rc=%d out=%s", rc, out)
	}
}

func TestRunEmptyCommand(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"   "}}`)
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("empty command: rc=%d out=%s", rc, out)
	}
}

func TestRunAllow(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 0 || decisionOf(t, out) != "allow" {
		t.Errorf("allow: rc=%d out=%s", rc, out)
	}
}

func TestRunDenyExit2(t *testing.T) {
	setupRun(t, "allow git status ANY\ndeny git push ANY\n")
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git push"},"cwd":"/tmp"}`)
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("deny: rc=%d out=%s", rc, out)
	}
}

func TestRunCodexEndToEnd(t *testing.T) {
	setupRun(t, "allow git status ANY\ndeny git push ANY\n")
	cases := []struct {
		name           string
		in             string
		wantDecision   string
		wantReason     string
		wantUpdatedCmd string
	}{
		{"allow re-emits updatedInput", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`, "allow", "", "git status"},
		{"deny keeps its reason", `{"tool_name":"Bash","tool_input":{"command":"git push"},"cwd":"/tmp"}`, "deny", "", ""},
		{"fallthrough maps to deny", `{"tool_name":"Bash","tool_input":{"command":"git fetch"},"cwd":"/tmp"}`, "deny", "no allow rule matched", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rc, out := runWithH(t, codexHarness{}, c.in)
			if rc != 0 {
				t.Fatalf("rc = %d, want 0 (codex always exits 0); out=%s", rc, out)
			}
			var obj struct {
				Hook struct {
					Decision string         `json:"permissionDecision"`
					Reason   string         `json:"permissionDecisionReason"`
					Updated  map[string]any `json:"updatedInput"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(out), &obj); err != nil {
				t.Fatalf("bad JSON %q: %v", out, err)
			}
			if obj.Hook.Decision != c.wantDecision {
				t.Errorf("decision = %q, want %q", obj.Hook.Decision, c.wantDecision)
			}
			if c.wantReason != "" && !strings.Contains(obj.Hook.Reason, c.wantReason) {
				t.Errorf("reason = %q, want substring %q", obj.Hook.Reason, c.wantReason)
			}
			if got, _ := obj.Hook.Updated["command"].(string); got != c.wantUpdatedCmd {
				t.Errorf("updatedInput.command = %q, want %q", got, c.wantUpdatedCmd)
			}
		})
	}
}

func TestRunCopilotEndToEnd(t *testing.T) {
	setupRun(t, "allow git status ANY\ndeny git push ANY\n")
	cases := []struct {
		name         string
		in           string
		wantRC       int
		wantContains string
		wantEmpty    bool
	}{
		{"allow", `{"toolName":"bash","toolArgs":{"command":"git status"},"cwd":"/tmp"}`, 0, `"permissionDecision":"allow"`, false},
		{"deny exits 2 with reason", `{"toolName":"bash","toolArgs":{"command":"git push"},"cwd":"/tmp"}`, 2, `"permissionDecision":"deny"`, false},
		{"fallthrough maps to deny", `{"toolName":"bash","toolArgs":{"command":"git fetch"},"cwd":"/tmp"}`, 2, "no allow rule matched", false},
		{"non-bash defers to Copilot", `{"toolName":"view","toolArgs":{"file_path":"/x"},"cwd":"/tmp"}`, 0, "", true},
		{"malformed input denies", `{not json`, 2, "malformed hook input", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rc, out := runWithH(t, copilotHarness{}, c.in)
			if rc != c.wantRC {
				t.Fatalf("rc = %d, want %d; out=%s", rc, c.wantRC, out)
			}
			if c.wantEmpty && out != "" {
				t.Errorf("stdout = %q, want empty", out)
			}
			if c.wantContains != "" && !strings.Contains(out, c.wantContains) {
				t.Errorf("stdout = %q, want substring %q", out, c.wantContains)
			}
		})
	}
}

func TestHarnessUnresolvableHome(t *testing.T) {
	old := hookRootFn
	hookRootFn = func() string { return "" }
	t.Cleanup(func() { hookRootFn = old })

	in := `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`
	if rc, out := runWith(t, in); rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("claude: rc=%d out=%s", rc, out)
	}
	if rc, out := runWithH(t, codexHarness{}, in); rc != 0 || decisionOf(t, out) != "deny" {
		t.Errorf("codex: rc=%d (must be 0 for Codex to block) out=%s", rc, out)
	}
	inCopilot := `{"toolName":"bash","toolArgs":{"command":"git status"},"cwd":"/tmp"}`
	if rc, out := runWithH(t, copilotHarness{}, inCopilot); rc != 2 || !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Errorf("copilot: rc=%d out=%s", rc, out)
	}
}

func TestDispatchHookPreToolUse(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	var out, errb bytes.Buffer
	stdin := strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	rc := dispatch([]string{"hook", "pretooluse"}, stdin, &out, &errb)
	if rc != 0 || decisionOf(t, out.String()) != "allow" {
		t.Errorf("hook pretooluse allow: rc=%d out=%s", rc, out.String())
	}
}

func TestDispatchHookBadEvent(t *testing.T) {
	for _, args := range [][]string{{"hook"}, {"hook", "bogus"}} {
		var out, errb bytes.Buffer
		rc := dispatch(args, failingReader{}, &out, &errb)
		if rc != 2 || !strings.Contains(errb.String(), "supported event") {
			t.Errorf("%v: rc=%d err=%q", args, rc, errb.String())
		}
		if out.Len() != 0 {
			t.Errorf("%v leaked stdout: %q", args, out.String())
		}
	}
}

func TestDefaultHookRootReturnsValidPath(t *testing.T) {
	root := passwdHookRoot()
	if root == "" {
		t.Fatal("passwdHookRoot returned empty string")
	}
	if !filepath.IsAbs(root) {
		t.Errorf("passwdHookRoot should return an absolute path, got %q", root)
	}
	if !strings.HasSuffix(root, ".shizo") {
		t.Errorf("passwdHookRoot should end in .shizo, got %q", root)
	}
}

func TestHookDeniesWhenHookRootEmpty(t *testing.T) {
	old := hookRootFn
	hookRootFn = func() string { return "" }
	t.Cleanup(func() { hookRootFn = old })

	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("empty hookRoot should deny: rc=%d out=%s", rc, out)
	}
}

func TestRootDeniedUnderNono(t *testing.T) {
	if reason := rootBlocksNono(0, "nono"); reason == "" {
		t.Error("euid=0 + nono should produce a deny reason")
	}
	if reason := rootBlocksNono(0, "dangerously-none"); reason != "" {
		t.Errorf("euid=0 + dangerously-none should not deny, got %q", reason)
	}
	if reason := rootBlocksNono(1000, "nono"); reason != "" {
		t.Errorf("euid=1000 + nono should not deny, got %q", reason)
	}
}

func TestLoadConfigRootGate(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	mkExe(t, bin, "git")
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)

	old := euidFn
	euidFn = func() int { return 0 }
	defer func() { euidFn = old }()

	cfg := loadConfig(filepath.Join(root, "global", "rules"), "", root)
	if !cfg.denyAll {
		t.Error("loadConfig should deny-all when euid=0 under sandbox nono")
	}
	if !strings.Contains(cfg.denyReason, "non-root") {
		t.Errorf("deny reason should mention non-root, got %q", cfg.denyReason)
	}
}

func TestRunAutomodeDefer(t *testing.T) {
	setupRun(t, "returntype automode\nallow git status ANY\n")
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 0 || decisionOf(t, out) != "allow" {
		t.Errorf("automode allow should emit allow: rc=%d out=%q", rc, out)
	}
	rc, out = runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git log"},"cwd":"/tmp"}`)
	if rc != 0 || out != "defer" {
		t.Errorf("automode unmatched should defer: rc=%d out=%q", rc, out)
	}
	setupRun(t, "returntype automode\ndeny git push ANY\n")
	rc, out = runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git push"},"cwd":"/tmp"}`)
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("automode deny: rc=%d out=%q", rc, out)
	}
}

func TestRunAutomodeExplicitAskNotDeferred(t *testing.T) {
	bin := setupRun(t, "returntype automode\nask rm HAS -rf\nallow rm ANY\n")
	mkExe(t, bin, "rm")
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"rm -rf /tmp/x"},"cwd":"/tmp"}`)
	if rc != 0 {
		t.Errorf("explicit ask: rc=%d", rc)
	}
	if out == "defer" {
		t.Error("explicit ask rule must not defer in automode")
	}
	if decisionOf(t, out) != "ask" {
		t.Errorf("explicit ask should emit ask decision, got %q", out)
	}
}

func TestRunDeniesChangeablePathEntry(t *testing.T) {
	needs(t, os.Geteuid() != 0, "sandbox nono denies everything as root")
	bin := setupRun(t, "allow git status ANY\nallow cp ANY\nallow mkdir ANY\n")
	mkExe(t, bin, "cp")
	mkExe(t, bin, "mkdir")
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ path, want string }{
		{ws + "/bin:" + bin, "deny"},
		{ws + "/missing:" + bin, "deny"},
		{bin + ":" + ws + "/bin", "allow"},
	} {
		t.Setenv("PATH", tc.path)
		for _, cmd := range []string{
			"git status",
			"cp payload bin/git && git status",
			"mkdir bin && cp payload bin/git && git status",
			"cp payload bin/git | git status",
		} {
			input, err := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": ws, "tool_input": map[string]string{"command": cmd}})
			if err != nil {
				t.Fatal(err)
			}
			_, out := runWith(t, string(input))
			if got := decisionOf(t, out); got != tc.want || got == "deny" && !strings.Contains(out, "can be changed inside the sandbox") {
				t.Errorf("%q with PATH=%q: got %s, want %s", cmd, tc.path, out, tc.want)
			}
		}
	}
}

func TestCurrentEnvironProbesOnlyInSandbox(t *testing.T) {
	for capFile, want := range map[string]bool{"": false, "/tmp/fake-cap": true} {
		t.Setenv("NONO_CAP_FILE", capFile)
		if got := currentEnviron().probe != nil; got != want {
			t.Errorf("NONO_CAP_FILE=%q: probe set = %v, want %v", capFile, got, want)
		}
	}
}
