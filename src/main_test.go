package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setupRun points SHIZO_DIR at a temp install with a global/rules
// file and a trusted bin dir, and marks the process sandboxed.
func setupRun(t *testing.T, rulesBody string) string {
	t.Helper()
	root := t.TempDir()
	bin := t.TempDir()
	mkExe(t, bin, "git")
	// Root bypasses file permissions, so chmod-based lockdown can't simulate
	// a read-only attestation store — use dangerously-none to skip the
	// sandbox gate and writability probe that are untestable as root.
	sandbox := "sandbox nono"
	if euidFn() == 0 {
		sandbox = "sandbox dangerously-none"
	}
	body := sandbox + "\ntrust " + bin + "\n" + rulesBody
	writeFile(t, root, "global/rules", body)
	t.Setenv("SHIZO_DIR", root)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir()) // isolate logs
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

// lockdownAttestDir makes the attestation store and its parent read-only so
// the store-writability probe in verifyAttestation passes.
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

// End-to-end pipeline runs for the non-Claude adapters: raw stdin in, exit
// code + envelope out, with no unit-level Emit stubbing.
func TestRunCodexEndToEnd(t *testing.T) {
	setupRun(t, "allow git status ANY\ndeny git push ANY\n")
	cases := []struct {
		name           string
		in             string
		wantDecision   string
		wantReason     string // substring; "" = unchecked
		wantUpdatedCmd string // "" = absent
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
		wantContains string // "" = unchecked
		wantEmpty    bool   // stdout must be empty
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

// No decision may run unlogged (§4.3): the direct entrypoints skip shizo.sh's
// writable-log preflight, so runHarness runs it in-process — an unwritable log
// dir denies before evaluation, through each adapter's own blocking shape
// (Codex must exit 0 with a parsed deny; a bare exit 2 fails open there).
func TestLogPreflightDenies(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	// Make HOME a regular file so the log dir cannot be created.
	homeFile := writeFile(t, t.TempDir(), "home", "x")
	t.Setenv("HOME", homeFile)

	in := `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`
	if rc, out := runWith(t, in); rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("claude preflight: rc=%d out=%s", rc, out)
	}
	if rc, out := runWithH(t, codexHarness{}, in); rc != 0 || decisionOf(t, out) != "deny" {
		t.Errorf("codex preflight: rc=%d (must be 0 for Codex to block) out=%s", rc, out)
	}
	inCopilot := `{"toolName":"bash","toolArgs":{"command":"git status"},"cwd":"/tmp"}`
	if rc, out := runWithH(t, copilotHarness{}, inCopilot); rc != 2 || !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Errorf("copilot preflight: rc=%d out=%s", rc, out)
	}
}

// An individual append failure after the preflight passed must not alter the
// verdict (EVALUATION.md: logging is best effort once the dir is usable).
func TestAppendFailureDoesNotChangeDecision(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	logs := filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	// Make the daily log path a directory: the preflight probe (shizo.log)
	// still passes, but the append to the daily file fails.
	if err := os.Mkdir(filepath.Join(logs, time.Now().Format("2006-01-02")+".jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 0 || decisionOf(t, out) != "allow" {
		t.Errorf("append failure changed decision: rc=%d out=%s", rc, out)
	}
}

// The decision log records the hook's cwd so lines can be attributed to a
// project (§4.3); a harness that sends no cwd yields no cwd key.
func TestLogLineRecordsCwd(t *testing.T) {
	cases := []struct {
		name, in string
		wantCwd  any // nil = key absent
	}{
		{"cwd present", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/work/proj","session_id":"s1"}`, "/work/proj"},
		{"cwd absent", `{"tool_name":"Bash","tool_input":{"command":"git status"},"session_id":"s1"}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupRun(t, "allow git status ANY\n")
			runWith(t, c.in)
			path := filepath.Join(os.Getenv("HOME"), ".shizo", "logs", time.Now().Format("2006-01-02")+".jsonl")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var line map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(b), &line); err != nil {
				t.Fatalf("bad log line %q: %v", b, err)
			}
			if got := line["cwd"]; got != c.wantCwd {
				t.Errorf("cwd = %v, want %v; line=%s", got, c.wantCwd, b)
			}
			if line["session_id"] != "s1" || line["decision"] != "allow" {
				t.Errorf("existing fields changed: %s", b)
			}
		})
	}
}

// When the password-database lookup cannot determine the home directory, the
// deny must go through the adapter's Emit: Codex blocks only on a parsed deny
// (exit 0 + JSON) or exit 2 with a non-empty stderr reason, so the old
// hardcoded `return 2` failed open there (docs/CODEX.md).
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

func TestRunHelp(t *testing.T) {
	cases := []struct {
		args []string
		want string // a substring unique to the expected usage
	}{
		{nil, "usage: shizo [command]"},
		{[]string{"hook"}, "usage: shizo hook <event>"},
		{[]string{"validate"}, "usage: shizo validate"},
		{[]string{"attest"}, "usage: shizo attest"},
		{[]string{"edit"}, "usage: shizo edit"},
		{[]string{"test"}, "usage: shizo test"},
		{[]string{"selfcheck"}, "usage: shizo selfcheck"},
		{[]string{"bogus"}, "usage: shizo [command]"}, // unknown -> root
	}
	for _, c := range cases {
		var out bytes.Buffer
		rc := runHelp(c.args, &out)
		if rc != 0 {
			t.Errorf("help %v: rc=%d, want 0", c.args, rc)
		}
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("help %v: output %q missing %q", c.args, out.String(), c.want)
		}
		// A help request must never emit a hook decision.
		if strings.Contains(out.String(), "permissionDecision") {
			t.Errorf("help %v leaked a hook decision: %q", c.args, out.String())
		}
	}
}

// An unknown subcommand must error (exit 2) instead of falling through to hook
// mode and blocking on stdin.
func TestDispatchUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	// stdin is a command JSON that would ALLOW in hook mode; a stray arg must
	// not let that through — it must error without reading stdin.
	stdin := strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`)
	rc := dispatch([]string{"halp"}, stdin, &out, &errb)
	if rc != 2 || !strings.Contains(errb.String(), "unknown command") {
		t.Errorf("unknown command: rc=%d err=%q out=%q", rc, errb.String(), out.String())
	}
	if strings.Contains(out.String(), "permissionDecision") {
		t.Errorf("unknown command leaked a hook decision: %q", out.String())
	}
}

// dispatch("hook", "pretooluse", ...) must behave exactly as arg-less run() did
// before this change: hook JSON on stdin -> a decision.
func TestDispatchHookPreToolUse(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	var out, errb bytes.Buffer
	stdin := strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	rc := dispatch([]string{"hook", "pretooluse"}, stdin, &out, &errb)
	if rc != 0 || decisionOf(t, out.String()) != "allow" {
		t.Errorf("hook pretooluse allow: rc=%d out=%s", rc, out.String())
	}
}

// A missing or unknown hook event must exit 2 without reading stdin.
func TestDispatchHookBadEvent(t *testing.T) {
	for _, args := range [][]string{{"hook"}, {"hook", "bogus"}} {
		var out, errb bytes.Buffer
		rc := dispatch(args, failingReader{}, &out, &errb)
		if rc != 2 || !strings.Contains(errb.String(), "supported event") {
			t.Errorf("%v: rc=%d err=%q", args, rc, errb.String())
		}
		if strings.Contains(out.String(), "permissionDecision") {
			t.Errorf("%v leaked a hook decision: %q", args, out.String())
		}
	}
}

// failingReader errors on any Read; used to prove a code path never reads stdin.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	panic("stdin was read")
}

// Arg-less must print usage and exit 0 without ever touching stdin (it must
// not block waiting for hook JSON that will never arrive).
func TestDispatchArglessNeverReadsStdin(t *testing.T) {
	var out, errb bytes.Buffer
	rc := dispatch(nil, failingReader{}, &out, &errb)
	if rc != 0 {
		t.Errorf("arg-less: rc=%d, want 0", rc)
	}
	if !strings.Contains(out.String(), "usage: shizo [command]") {
		t.Errorf("arg-less: output %q missing usage", out.String())
	}
	if strings.Contains(out.String(), "permissionDecision") {
		t.Errorf("arg-less leaked a hook decision: %q", out.String())
	}
}

func TestDefaultHookRootReturnsValidPath(t *testing.T) {
	root := defaultHookRoot()
	if root == "" {
		t.Fatal("defaultHookRoot returned empty string")
	}
	if !filepath.IsAbs(root) {
		t.Errorf("defaultHookRoot should return an absolute path, got %q", root)
	}
	if !strings.HasSuffix(root, ".shizo") {
		t.Errorf("defaultHookRoot should end in .shizo, got %q", root)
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
	// allow-rule match -> emit allow decision, exit 0 (only fallthrough defers)
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 0 || decisionOf(t, out) != "allow" {
		t.Errorf("automode allow should emit allow: rc=%d out=%q", rc, out)
	}
	// unmatched (ask fallthrough) -> defer sentinel, exit 0
	rc, out = runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git log"},"cwd":"/tmp"}`)
	if rc != 0 || out != "defer" {
		t.Errorf("automode unmatched should defer: rc=%d out=%q", rc, out)
	}
	// deny-rule match still emits the deny object on exit 2
	setupRun(t, "returntype automode\ndeny git push ANY\n")
	rc, out = runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git push"},"cwd":"/tmp"}`)
	if rc != 2 || decisionOf(t, out) != "deny" {
		t.Errorf("automode deny: rc=%d out=%q", rc, out)
	}
}

func TestRunAutomodeExplicitAskNotDeferred(t *testing.T) {
	bin := setupRun(t, "returntype automode\nask rm HAS -rf\nallow rm ANY\n")
	mkExe(t, bin, "rm")
	// explicit ask rule -> should emit ask decision, NOT defer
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
