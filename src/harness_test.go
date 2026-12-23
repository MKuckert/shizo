package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every registered harness must name itself the way its registry key does —
// the CLI dispatches on that key, so a mismatch would be invisible until an
// operator typed it.
func TestHarnessRegistry(t *testing.T) {
	if _, ok := harnessByName("pretooluse"); !ok {
		t.Fatal("registry is missing the pretooluse (claude) harness")
	}
	for name, h := range harnesses {
		if h.Name() != name {
			t.Errorf("harness %q: Name() = %q, want the registry key", name, h.Name())
		}
	}
}

func TestParseSnakeInput(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantCmd string
		wantErr string // substring of the deny reason; "" = no error
	}{
		{"valid", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/w","session_id":"s1"}`, "git status", ""},
		{"malformed json", `{not json`, "", "malformed hook input"},
		{"missing command", `{"tool_name":"Bash","tool_input":{}}`, "", "empty command"},
		{"blank command", `{"tool_name":"Bash","tool_input":{"command":"  "}}`, "", "empty command"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := parseSnakeInput([]byte(c.raw))
			if (err != "") != (c.wantErr != "") {
				t.Fatalf("err = %q, want presence of %q", err, c.wantErr)
			}
			if c.wantErr != "" && !strings.Contains(err, c.wantErr) {
				t.Fatalf("err = %q, want substring %q", err, c.wantErr)
			}
			if err == "" && in.ToolInput.Command != c.wantCmd {
				t.Errorf("command = %q, want %q", in.ToolInput.Command, c.wantCmd)
			}
		})
	}
}

// emitEnvelope decodes a Claude/Codex-style hookSpecificOutput envelope.
func emitEnvelope(t *testing.T, body string) map[string]any {
	t.Helper()
	var obj struct {
		HookSpecificOutput map[string]any `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("envelope is not JSON: %v\n%s", err, body)
	}
	if obj.HookSpecificOutput == nil {
		t.Fatalf("envelope has no hookSpecificOutput: %s", body)
	}
	return obj.HookSpecificOutput
}

// claude Emit: allow/ask exit 0, deny exits 2; automode defers only the
// unmatched fallthrough (kindUndecided), never an explicit ask rule.
func TestClaudeEmit(t *testing.T) {
	cases := []struct {
		name         string
		cfg          *config
		outcome      Outcome
		wantExit     int
		wantDecision string // "" = no envelope (defer sentinel)
		wantDefer    bool
	}{
		{"allow", &config{returnMode: "decision"}, Outcome{kindAllow, "rule: allow git status ANY"}, 0, "allow", false},
		{"ask rule", &config{returnMode: "decision"}, Outcome{kindAsk, "ask rule matched"}, 0, "ask", false},
		{"fallthrough", &config{returnMode: "decision"}, Outcome{kindUndecided, "no rule matches: git log"}, 0, "ask", false},
		{"deny", &config{returnMode: "decision"}, Outcome{kindDeny, "rule: deny git push ANY"}, 2, "deny", false},
		{"automode fallthrough defers", &config{returnMode: "automode"}, Outcome{kindUndecided, "no rule matches: git log"}, 0, "", true},
		{"automode ask rule does not defer", &config{returnMode: "automode"}, Outcome{kindAsk, "ask rule matched"}, 0, "ask", false},
		{"automode deny still denies", &config{returnMode: "automode"}, Outcome{kindDeny, "rule: deny git push ANY"}, 2, "deny", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			rc := claudeHarness{}.Emit(&out, hookInput{}, c.cfg, c.outcome)
			if rc != c.wantExit {
				t.Fatalf("exit = %d, want %d (body %q)", rc, c.wantExit, out.String())
			}
			if c.wantDefer {
				if out.String() != "defer" {
					t.Fatalf("body = %q, want the defer sentinel", out.String())
				}
				return
			}
			env := emitEnvelope(t, out.String())
			if env["hookEventName"] != "PreToolUse" {
				t.Errorf("hookEventName = %v, want PreToolUse", env["hookEventName"])
			}
			if env["permissionDecision"] != c.wantDecision {
				t.Errorf("permissionDecision = %v, want %q", env["permissionDecision"], c.wantDecision)
			}
			if env["permissionDecisionReason"] != c.outcome.Reason {
				t.Errorf("reason = %v, want %q", env["permissionDecisionReason"], c.outcome.Reason)
			}
		})
	}
}

// codex Emit: allow re-emits the command as updatedInput (the documented
// no-block rewrite shape); ask and the unmatched fallthrough downgrade to
// deny because Codex proceeds on both ("ask" is parsed-but-unsupported, empty
// output continues). Codex always exits 0 — the decision rides in the JSON,
// and every non-zero exit without a stderr reason fails open.
func TestCodexEmit(t *testing.T) {
	in := hookInput{}
	in.ToolInput.Command = "git push"
	cases := []struct {
		name         string
		outcome      Outcome
		wantDecision string
		wantReason   string // "" = no reason field expected; "<updated>" = updatedInput check
		wantUpdate   bool
	}{
		{"allow", Outcome{kindAllow, "rule: allow git push ANY"}, "allow", "", true},
		{"deny", Outcome{kindDeny, "rule: deny git push HAS --force"}, "deny", "rule: deny git push HAS --force", false},
		{"ask downgrades to deny", Outcome{kindAsk, "ask rule matched"}, "deny", "shizo asks for confirmation, but Codex has no ask — denied instead: ask rule matched", false},
		{"fallthrough downgrades to deny", Outcome{kindUndecided, "no rule matches: git push"}, "deny", "no allow rule matched, and Codex has no ask — denied instead: no rule matches: git push", false},
		{"empty deny reason gets a fallback", Outcome{kindDeny, ""}, "deny", "denied by shizo", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			rc := codexHarness{}.Emit(&out, in, nil, c.outcome)
			if rc != 0 {
				t.Fatalf("exit = %d, want 0 (Codex blocks only on exit-0 JSON or exit-2+stderr)", rc)
			}
			env := emitEnvelope(t, out.String())
			if env["hookEventName"] != "PreToolUse" {
				t.Errorf("hookEventName = %v, want PreToolUse", env["hookEventName"])
			}
			if env["permissionDecision"] != c.wantDecision {
				t.Errorf("permissionDecision = %v, want %q", env["permissionDecision"], c.wantDecision)
			}
			if c.wantUpdate {
				upd, ok := env["updatedInput"].(map[string]any)
				if !ok || upd["command"] != "git push" {
					t.Errorf("updatedInput = %v, want {command: git push}", env["updatedInput"])
				}
			} else if _, present := env["updatedInput"]; present {
				t.Errorf("updatedInput present on a non-allow: %v", env["updatedInput"])
			}
			if c.wantReason != "" {
				if env["permissionDecisionReason"] != c.wantReason {
					t.Errorf("reason = %v, want %q", env["permissionDecisionReason"], c.wantReason)
				}
			}
		})
	}
}

// An unknown or missing hook event must error (exit 2) without reading stdin.
func TestDispatchHookUnknownEvent(t *testing.T) {
	for _, args := range [][]string{{"hook"}, {"hook", "bogus"}} {
		var out, errb bytes.Buffer
		stdin := strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`)
		rc := dispatch(args, stdin, &out, &errb)
		if rc != 2 {
			t.Errorf("dispatch %v: rc = %d, want 2", args, rc)
		}
		if !strings.Contains(errb.String(), "hook requires a supported event") {
			t.Errorf("dispatch %v: stderr = %q, want the usage error", args, errb.String())
		}
		if out.Len() != 0 {
			t.Errorf("dispatch %v leaked stdout: %q", args, out.String())
		}
	}
}

// copilot Parse accepts both payload shapes (native camelCase, PascalCase
// PreToolUse snake_case) and three tool-args encodings (object, JSON string
// of an object, bare command string). A non-bash tool parses cleanly with an
// empty command so the pipeline defers instead of denying.
func TestCopilotParse(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantTool string
		wantCmd  string
		wantErr  string // substring of the deny reason; "" = no error
	}{
		{"camelCase object args", `{"toolName":"bash","toolArgs":{"command":"git status"},"cwd":"/w","sessionId":"s1"}`, "bash", "git status", ""},
		{"snake_case object args", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/w","session_id":"s1"}`, "Bash", "git status", ""},
		{"camelCase JSON-string args", `{"toolName":"bash","toolArgs":"{\"command\":\"git status\"}"}`, "bash", "git status", ""},
		{"camelCase bare-string args", `{"toolName":"bash","toolArgs":"git status"}`, "bash", "git status", ""},
		{"snake_case JSON-string args", `{"tool_name":"Bash","tool_input":"{\"command\":\"git status\"}"}`, "Bash", "git status", ""},
		{"non-bash tool defers", `{"toolName":"view","toolArgs":{"file_path":"/x"}}`, "view", "", ""},
		{"malformed json", `{not json`, "", "", "malformed hook input"},
		{"missing tool name", `{"toolArgs":{"command":"x"}}`, "", "", "missing tool name"},
		{"bash with absent args", `{"toolName":"bash"}`, "bash", "", "empty command"},
		{"bash with null args", `{"toolName":"bash","toolArgs":null}`, "bash", "", "empty command"},
		{"bash with blank command", `{"toolName":"bash","toolArgs":{"command":"  "}}`, "bash", "", "empty command"},
		{"bash with malformed args", `{"toolName":"bash","toolArgs":123}`, "bash", "", "malformed tool args"},
		{"mixed payload prefers snake_case", `{"toolName":"bash","toolArgs":{"command":"from-camel"},"tool_name":"Bash","tool_input":{"command":"from-snake"}}`, "Bash", "from-snake", ""},
		{"non-string command in args object", `{"toolName":"bash","toolArgs":{"command":42}}`, "bash", "", "malformed tool args"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := copilotHarness{}.Parse([]byte(c.raw))
			if (err != "") != (c.wantErr != "") {
				t.Fatalf("err = %q, want presence of %q", err, c.wantErr)
			}
			if c.wantErr != "" && !strings.Contains(err, c.wantErr) {
				t.Fatalf("err = %q, want substring %q", err, c.wantErr)
			}
			if err == "" {
				if in.ToolName != c.wantTool {
					t.Errorf("tool = %q, want %q", in.ToolName, c.wantTool)
				}
				if in.ToolInput.Command != c.wantCmd {
					t.Errorf("command = %q, want %q", in.ToolInput.Command, c.wantCmd)
				}
			}
		})
	}
}

// copilot Handles gates only the shell tool, in either spelling.
func TestCopilotHandles(t *testing.T) {
	for _, c := range []struct {
		name string
		want bool
	}{
		{"bash", true},
		{"Bash", true},
		{"view", false},
		{"powershell", false},
		{"", false},
	} {
		in := hookInput{}
		in.ToolName = c.name
		if got := (copilotHarness{}).Handles(in); got != c.want {
			t.Errorf("Handles(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

// copilotEmitBody decodes Copilot's bare top-level decision object.
func copilotEmitBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("envelope is not JSON: %v\n%s", err, body)
	}
	return obj
}

// copilot Emit: allow and deferrals exit 0; deny exits 2 (Copilot merges the
// stdout JSON with the exit-2 deny, so the reason survives). ask and the bash
// fallthrough downgrade to deny in decision mode (auto-approval bug
// github/copilot-cli#3590); automode defers only the fallthrough; a non-bash
// tool always defers with empty output.
func TestCopilotEmit(t *testing.T) {
	bashIn := hookInput{}
	bashIn.ToolName = "bash"
	bashIn.ToolInput.Command = "git push"
	nonBashIn := hookInput{}
	nonBashIn.ToolName = "view"
	decision := &config{returnMode: "decision"}
	auto := &config{returnMode: "automode"}
	cases := []struct {
		name       string
		in         hookInput
		cfg        *config
		outcome    Outcome
		wantExit   int
		wantBody   string // exact body; "" = empty output (defer)
		wantReason string // checked when wantBody is unset
	}{
		{"allow", bashIn, decision, Outcome{kindAllow, "rule: allow git push ANY"}, 0, `{"permissionDecision":"allow"}`, ""},
		{"deny", bashIn, decision, Outcome{kindDeny, "denied by rule: deny git push HAS --force"}, 2, "", "denied by rule: deny git push HAS --force"},
		{"ask downgrades to deny", bashIn, decision, Outcome{kindAsk, "ask rule matched"}, 2, "", "shizo asks for confirmation, but Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: ask rule matched"},
		{"fallthrough downgrades to deny", bashIn, decision, Outcome{kindUndecided, "no rule matches: git push"}, 2, "", "no allow rule matched, and Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: no rule matches: git push"},
		{"automode fallthrough defers", bashIn, auto, Outcome{kindUndecided, "no rule matches: git push"}, 0, "", ""},
		{"automode ask rule does not defer", bashIn, auto, Outcome{kindAsk, "ask rule matched"}, 2, "", "shizo asks for confirmation, but Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: ask rule matched"},
		{"non-bash tool defers", nonBashIn, decision, Outcome{kindUndecided, "no shizo policy for tool: view"}, 0, "", ""},
		{"empty deny reason gets a fallback", bashIn, decision, Outcome{kindDeny, ""}, 2, "", "denied by shizo"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			rc := copilotHarness{}.Emit(&out, c.in, c.cfg, c.outcome)
			if rc != c.wantExit {
				t.Fatalf("exit = %d, want %d (body %q)", rc, c.wantExit, out.String())
			}
			if c.wantBody != "" {
				if out.String() != c.wantBody {
					t.Fatalf("body = %q, want %q", out.String(), c.wantBody)
				}
				return
			}
			if c.wantReason == "" {
				if out.String() != "" {
					t.Fatalf("body = %q, want empty (defer)", out.String())
				}
				return
			}
			obj := copilotEmitBody(t, out.String())
			if obj["permissionDecision"] != "deny" {
				t.Errorf("permissionDecision = %v, want deny", obj["permissionDecision"])
			}
			if obj["permissionDecisionReason"] != c.wantReason {
				t.Errorf("reason = %v, want %q", obj["permissionDecisionReason"], c.wantReason)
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

// Each adapter's source of the project directory (docs/ARCHITECTURE.md
// "Assumptions"), from raw payload to the directory the driver validates.
func TestProjectDirSource(t *testing.T) {
	env := hookEnv{workingDir: "/wd", claudeProjectDir: "/env"}
	cases := []struct {
		name string
		h    Harness
		raw  string // appended to a valid payload with cwd /cwd
		want string
	}{
		{"claude: environment", claudeHarness{}, ``, "/env"},
		{"claude: payload wins", claudeHarness{}, `,"project_dir":"/sent"`, "/sent"},
		{"claude: empty payload is no fallback", claudeHarness{}, `,"project_dir":""`, ""},
		{"claude: null payload is no fallback", claudeHarness{}, `,"project_dir":null`, ""},
		{"claude: relative payload is no fallback", claudeHarness{}, `,"project_dir":"sent"`, "sent"},
		{"codex: working directory", codexHarness{}, ``, "/wd"},
		{"codex: ignores the payload", codexHarness{}, `,"project_dir":"/sent"`, "/wd"},
		{"copilot: payload cwd", copilotHarness{}, ``, "/cwd"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, reason := c.h.Parse([]byte(`{"tool_name":"Bash","tool_input":{"command":"ls"},"cwd":"/cwd"` + c.raw + `}`))
			if reason != "" {
				t.Fatal(reason)
			}
			if got := c.h.ProjectDir(in, env); got != c.want {
				t.Errorf("project dir = %q, want %q", got, c.want)
			}
		})
	}
	if _, reason := (claudeHarness{}).Parse([]byte(`{"tool_input":{"command":"ls"},"project_dir":5}`)); reason == "" {
		t.Error("a project_dir that is no string must be malformed input")
	}
}

// setupProject is setupRun plus an attested project tier in the returned directory.
func setupProject(t *testing.T, global, project string, gate trustGate) string {
	t.Helper()
	setupRun(t, global)
	root := hookRootFn()
	proj := t.TempDir()
	path := writeFile(t, proj, ".shizo", project)
	os.Chmod(root, 0o755)
	os.Chmod(attestDirIn(root), 0o755)
	attestProject(t, root, path, project, gate)
	lockdownAttestDir(t, root)
	return proj
}

// hookPayload builds a Claude-format payload; projectDir "" leaves the field out.
func hookPayload(t *testing.T, command, cwd, projectDir string) string {
	t.Helper()
	m := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}, "cwd": cwd}
	if projectDir != "" {
		m["project_dir"] = projectDir
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The project tier holds wherever the session's cwd is, and a .shizo in that
// cwd is not read (docs/RULES.md "Tiers").
func TestProjectTierFollowsProjectDir(t *testing.T) {
	proj := setupProject(t, "allow git log ANY\nallow git status ANY\n", "deny git log ANY\n", gateOff)
	outside := t.TempDir()
	cwds := []string{proj, filepath.Join(proj, "src"), filepath.Join(proj, ".claude", "worktrees", "x"), outside}
	for _, cwd := range cwds[1:] {
		// Unattested: reading it at all would deny everything.
		writeFile(t, cwd, ".shizo", "deny git status ANY\nallow git fetch ANY\n")
	}
	other := t.TempDir()

	hosts := []struct {
		name    string
		h       Harness
		env, wd string // CLAUDE_PROJECT_DIR and the hook's working directory
		sent    string // payload project_dir
	}{
		{"claude", claudeHarness{}, proj, other, ""},
		{"pi and opencode", claudeHarness{}, other, other, proj},
		{"codex", codexHarness{}, other, proj, ""},
	}
	for _, h := range hosts {
		for _, cwd := range cwds {
			t.Run(h.name+" "+strings.TrimPrefix(cwd, proj), func(t *testing.T) {
				t.Setenv("CLAUDE_PROJECT_DIR", h.env)
				t.Chdir(h.wd)
				for _, c := range []struct{ command, want string }{
					{"git log", "denied by rule: deny git log ANY"},
					{"git status", `"permissionDecision":"allow"`},
					{"git fetch", "no rule matches: git fetch"},
				} {
					if _, out := runWithH(t, h.h, hookPayload(t, c.command, cwd, h.sent)); !strings.Contains(out, c.want) {
						t.Errorf("%s: want %q, got %s", c.command, c.want, out)
					}
				}
			})
		}
	}

	// Copilot's cwd is the session directory, whatever the hook's environment says.
	t.Setenv("CLAUDE_PROJECT_DIR", other)
	t.Chdir(other)
	if rc, out := runWithH(t, copilotHarness{}, hookPayload(t, "git log", proj, "")); rc != 2 || !strings.Contains(out, "denied by rule: deny git log ANY") {
		t.Errorf("copilot: rc=%d out=%s", rc, out)
	}
}

// cwd still resolves relative command paths and contains redirects, while a
// relative project trust resolves against the project directory.
func TestCwdKeepsItsJobs(t *testing.T) {
	proj := setupProject(t, "project-trust under-cwd\nallow git status ANY\nallow tool ANY\n", "trust bin\ntrust src/tools\n", gateUnderCwd)
	src := filepath.Join(proj, "src")
	for _, d := range []string{"bin", "src/bin", "src/tools"} {
		mkExe(t, filepath.Join(proj, d), "tool")
	}
	cases := []struct{ command, cwd, projectDir, want string }{
		{"bin/tool", proj, proj, "allow"},
		{filepath.Join(proj, "bin/tool"), src, proj, "allow"},
		{"bin/tool", src, proj, "deny"}, // src/bin is not proj/bin
		{"tools/tool", src, proj, "allow"},
		{"src/tools/tool", src, proj, "deny"},
		// Containment is lexical; these paths need not exist, but must be outside /tmp.
		{"git status > out", "/work/proj/src", "/work/proj", "allow"},
		{"git status > /work/proj/out", "/work/proj/src", "/work/proj", "deny"},
		{"git status > ../out", "/work/proj/src", "/work/proj", "deny"},
	}
	for _, c := range cases {
		if _, out := runWith(t, hookPayload(t, c.command, c.cwd, c.projectDir)); decisionOf(t, out) != c.want {
			t.Errorf("%s in %s: want %s, got %s", c.command, c.cwd, c.want, out)
		}
	}
}

// Without an absolute project directory it is unknown which rules apply: deny
// in the harness's own blocking shape, with no fallback to cwd.
func TestUnusableProjectDirDenies(t *testing.T) {
	const payload = `{"tool_name":"Bash","tool_input":{"command":"git status"}%s}`
	const cwd = `,"cwd":"/tmp"`
	cases := []struct {
		name, fields, env string
		h                 Harness
		wantRC            int
	}{
		{"claude missing", cwd, "", claudeHarness{}, 2},
		{"claude relative", cwd, "proj", claudeHarness{}, 2},
		{"plugin empty", cwd + `,"project_dir":""`, "/tmp", claudeHarness{}, 2},
		{"plugin null", cwd + `,"project_dir":null`, "/tmp", claudeHarness{}, 2},
		{"plugin relative", cwd + `,"project_dir":"proj"`, "/tmp", claudeHarness{}, 2},
		{"copilot missing", ``, "/tmp", copilotHarness{}, 2},
		{"copilot empty", `,"cwd":""`, "/tmp", copilotHarness{}, 2},
		{"copilot relative", `,"cwd":"proj"`, "/tmp", copilotHarness{}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupRun(t, "allow git status ANY\n")
			t.Setenv("CLAUDE_PROJECT_DIR", c.env)
			rc, out := runWithH(t, c.h, fmt.Sprintf(payload, c.fields))
			if rc != c.wantRC || !strings.Contains(out, `"permissionDecision":"deny"`) {
				t.Errorf("rc=%d out=%s, want rc %d and a deny", rc, out, c.wantRC)
			}
			for _, want := range []string{"project directory", "shizo install pi-extension", "shizo install opencode-plugin"} {
				if !strings.Contains(out, want) {
					t.Errorf("reason lacks %q: %s", want, out)
				}
			}
		})
	}

	// Codex: the working directory cannot be determined once it is deleted.
	t.Run("codex missing", func(t *testing.T) {
		setupRun(t, "allow git status ANY\n")
		gone := filepath.Join(t.TempDir(), "gone")
		if err := os.Mkdir(gone, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(gone)
		if err := os.Remove(gone); err != nil {
			t.Fatal(err)
		}
		_, err := os.Getwd()
		needs(t, err != nil, "this system still resolves a deleted directory")
		rc, out := runWithH(t, codexHarness{}, fmt.Sprintf(payload, cwd))
		if rc != 0 || decisionOf(t, out) != "deny" || !strings.Contains(out, "project directory") {
			t.Errorf("rc=%d out=%s, want rc 0 and a deny naming the project directory", rc, out)
		}
	})
	for _, dir := range []string{"", "proj"} {
		if cfg := loadPolicy(t.TempDir(), dir); !cfg.denyAll || !strings.Contains(cfg.denyReason, "project directory") {
			t.Errorf("loadPolicy(%q) = %+v, want a deny-all naming the project directory", dir, cfg)
		}
	}
}

// A rule's reason reaches the agent (or the human confirming) through every
// adapter; pi and OpenCode: TestExtensionShowsReason.
func TestRuleReasonReachesHarness(t *testing.T) {
	setupRun(t, "deny git reset HAS --hard reason \"use 'git stash' or 'git restore <file>' instead\"\nask git push ANY reason \"pushes are reviewed\"\n")
	proj := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	t.Chdir(proj)
	const (
		deny = "denied by rule: deny git reset HAS --hard — use 'git stash' or 'git restore <file>' instead"
		ask  = "ask rule: ask git push ANY — pushes are reviewed"
	)
	for _, h := range []struct {
		h        Harness
		denyExit int
		askWire  string // Codex and Copilot turn an ask into a deny
	}{{claudeHarness{}, 2, "ask"}, {codexHarness{}, 0, "deny"}, {copilotHarness{}, 2, "deny"}} {
		for _, c := range []struct{ command, decision, reason string }{
			{"git reset --hard", "deny", deny},
			{"git push", h.askWire, ask},
		} {
			rc, out := runWithH(t, h.h, hookPayload(t, c.command, proj, ""))
			var top map[string]any
			if err := json.Unmarshal([]byte(out), &top); err != nil {
				t.Fatalf("%s %s: %v\n%s", h.h.Name(), c.command, err, out)
			}
			if nested, ok := top["hookSpecificOutput"].(map[string]any); ok {
				top = nested
			}
			reason, _ := top["permissionDecisionReason"].(string)
			if top["permissionDecision"] != c.decision || !strings.HasSuffix(reason, c.reason) || (c.decision == "deny" && rc != h.denyExit) {
				t.Errorf("%s %s: rc=%d %s", h.h.Name(), c.command, rc, out)
			}
		}
	}
}
