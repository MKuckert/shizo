package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

func newHook(t *testing.T, global, project string) *fixture {
	t.Helper()
	// Root bypasses file permissions, so chmod can't simulate a read-only
	// attestation store (docs/ARCHITECTURE.md "Residual risks").
	sandbox, capFile := "nono", "/tmp/fake-cap"
	if os.Geteuid() == 0 {
		sandbox, capFile = "dangerously-none", ""
	}
	f := newFixture(t).install("sandbox "+sandbox+"\ntrust $BIN\n"+global, project)
	f.Exe("git")
	testenv.Swap(t, &hookRootFn, func() string { return f.Root })
	records, _ := filepath.Glob(filepath.Join(gate.AttestDirIn(f.Root), "*"))
	testenv.Chmod(t, 0o444, records...)
	testenv.Chmod(t, 0o555, gate.AttestDirIn(f.Root), f.Root)
	t.Setenv("NONO_CAP_FILE", capFile)
	return f
}

type answer struct {
	rc               int
	raw              string
	decision, reason string
	updated          any
}

func parseAnswer(t *testing.T, rc int, raw string) answer {
	t.Helper()
	a := answer{rc: rc, raw: raw}
	if raw == "" || raw == "defer" {
		return a
	}
	var top map[string]any
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("bad JSON %q: %v", raw, err)
	}
	if nested, ok := top["hookSpecificOutput"].(map[string]any); ok {
		if top = nested; top["hookEventName"] != "PreToolUse" {
			t.Errorf("hookEventName = %v", top["hookEventName"])
		}
	}
	a.decision, _ = top["permissionDecision"].(string)
	a.reason, _ = top["permissionDecisionReason"].(string)
	a.updated = top["updatedInput"]
	return a
}

func (f *fixture) hook(h Harness, input string) answer {
	f.Helper()
	var out bytes.Buffer
	return parseAnswer(f.T, runHarness(h, strings.NewReader(input), &out), out.String())
}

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

const (
	codexAsks     = "shizo asks for confirmation, but Codex has no ask — denied instead: "
	codexNoRule   = "no allow rule matched, and Codex has no ask — denied instead: "
	copilotAsks   = "shizo asks for confirmation, but Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: "
	copilotNoRule = "no allow rule matched, and Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: "
)

// Codex proceeds on "ask" (parsed but unsupported), on empty output, and on
// every non-zero exit without a stderr reason, and rejects a bare allow
// without updatedInput (docs/CODEX.md "Decisions"). Copilot merges the stdout
// JSON with the exit-2 deny, so the reason survives (docs/COPILOT.md "Decisions").
func TestEmit(t *testing.T) {
	decision, automode := &gate.Policy{ReturnMode: "decision"}, &gate.Policy{ReturnMode: "automode"}
	for _, c := range []struct {
		h       Harness
		policy  *gate.Policy
		tool    string
		outcome gate.Outcome
		want    answer
	}{
		{claudeHarness{}, decision, "Bash", gate.Outcome{Kind: gate.KindAllow, Reason: "why"}, answer{decision: "allow", reason: "why"}},
		{claudeHarness{}, decision, "Bash", gate.Outcome{Kind: gate.KindAsk, Reason: "why"}, answer{decision: "ask", reason: "why"}},
		{claudeHarness{}, decision, "Bash", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{decision: "ask", reason: "why"}},
		{claudeHarness{}, decision, "Bash", gate.Outcome{Kind: gate.KindDeny, Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},
		{claudeHarness{}, automode, "Bash", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{raw: "defer"}},
		{claudeHarness{}, automode, "Bash", gate.Outcome{Kind: gate.KindAsk, Reason: "why"}, answer{decision: "ask", reason: "why"}},
		{claudeHarness{}, automode, "Bash", gate.Outcome{Kind: gate.KindDeny, Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},

		{claudeHarness{}, automode, "Bash", gate.Outcome{Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},
		{claudeHarness{}, automode, "Bash", gate.Outcome{Kind: -1, Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Reason: "why"}, answer{decision: "deny", reason: "why"}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: -1, Reason: "why"}, answer{decision: "deny", reason: "why"}},
		{copilotHarness{}, automode, "bash", gate.Outcome{Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},
		{copilotHarness{}, automode, "view", gate.Outcome{Kind: -1, Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},

		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: gate.KindAllow, Reason: "why"}, answer{decision: "allow", updated: map[string]any{"command": "git push"}}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: gate.KindDeny, Reason: "why"}, answer{decision: "deny", reason: "why"}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: gate.KindAsk, Reason: "why"}, answer{decision: "deny", reason: codexAsks + "why"}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{decision: "deny", reason: codexNoRule + "why"}},
		{codexHarness{}, nil, "Bash", gate.Outcome{Kind: gate.KindDeny, Reason: ""}, answer{decision: "deny", reason: "denied by shizo"}},

		{copilotHarness{}, decision, "bash", gate.Outcome{Kind: gate.KindAllow, Reason: "why"}, answer{decision: "allow"}},
		{copilotHarness{}, decision, "bash", gate.Outcome{Kind: gate.KindDeny, Reason: "why"}, answer{rc: 2, decision: "deny", reason: "why"}},
		{copilotHarness{}, decision, "bash", gate.Outcome{Kind: gate.KindAsk, Reason: "why"}, answer{rc: 2, decision: "deny", reason: copilotAsks + "why"}},
		{copilotHarness{}, decision, "bash", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{rc: 2, decision: "deny", reason: copilotNoRule + "why"}},
		{copilotHarness{}, automode, "bash", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{}},
		{copilotHarness{}, automode, "bash", gate.Outcome{Kind: gate.KindAsk, Reason: "why"}, answer{rc: 2, decision: "deny", reason: copilotAsks + "why"}},
		{copilotHarness{}, decision, "view", gate.Outcome{Kind: gate.KindUndecided, Reason: "why"}, answer{}},
		{copilotHarness{}, decision, "bash", gate.Outcome{Kind: gate.KindDeny, Reason: ""}, answer{rc: 2, decision: "deny", reason: "denied by shizo"}},
	} {
		in := hookInput{ToolName: c.tool}
		in.ToolInput.Command = "git push"
		var out bytes.Buffer
		got := parseAnswer(t, c.h.Emit(&out, in, c.policy, c.outcome), out.String())
		if got.decision != "" {
			got.raw = ""
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%T %+v %v:\n got %+v\nwant %+v", c.h, c.policy, c.outcome, got, c.want)
		}
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		name     string
		raw      string
		wantTool string
		wantCmd  string
		wantErr  string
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
	} {
		in, err := copilotHarness{}.Parse([]byte(c.raw))
		if (err != nil) != (c.wantErr != "") || err != nil && !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
		}
		if err == nil && (in.ToolName != c.wantTool || in.ToolInput.Command != c.wantCmd) {
			t.Errorf("%s: tool, command = %q, %q; want %q, %q", c.name, in.ToolName, in.ToolInput.Command, c.wantTool, c.wantCmd)
		}
	}
	for raw, want := range map[string]string{
		`{"tool_name":"Bash","tool_input":{"command":"git status"}}`: "",
		`{not json`:                            "malformed hook input",
		`{"tool_name":"Bash","tool_input":{}}`: "empty command",
		`{"tool_name":"Bash","tool_input":{"command":"  "}}`: "empty command",
		`{"tool_input":{"command":"ls"},"project_dir":5}`:    "malformed hook input",
	} {
		if in, err := (claudeHarness{}).Parse([]byte(raw)); (err == nil) != (want == "") ||
			err == nil && in.ToolInput.Command != "git status" || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %+v, %v; want %q", raw, in, err, want)
		}
	}
}

func TestCopilotHandles(t *testing.T) {
	for name, want := range map[string]bool{"bash": true, "Bash": true, "view": false, "powershell": false, "": false} {
		if got := (copilotHarness{}).Handles(hookInput{ToolName: name}); got != want {
			t.Errorf("Handles(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestHookEndToEnd(t *testing.T) {
	f := newHook(t, "allow git status ANY\ndeny git reset HAS --hard reason \"use 'git stash'\"\nask git push ANY reason \"reviewed\"\n", "")
	const deny, ask = "denied by rule: deny git reset HAS --hard — use 'git stash'", "ask rule: ask git push ANY — reviewed"
	bash := func(command string) string { return hookPayload(t, command, "/tmp", "") }
	for _, c := range []struct {
		h                Harness
		in               string
		rc               int
		decision, reason string
	}{
		{claudeHarness{}, bash("git status"), 0, "allow", ""},
		{claudeHarness{}, bash("git reset --hard"), 2, "deny", deny},
		{claudeHarness{}, bash("git push"), 0, "ask", ask},
		{claudeHarness{}, bash("  "), 2, "deny", "empty command"},
		{claudeHarness{}, "not json", 2, "deny", ""},
		{codexHarness{}, bash("git status"), 0, "allow", ""},
		{codexHarness{}, bash("git reset --hard"), 0, "deny", deny},
		{codexHarness{}, bash("git push"), 0, "deny", ask},
		{codexHarness{}, bash("git fetch"), 0, "deny", codexNoRule + "no rule matches: git fetch"},
		{copilotHarness{}, bash("git status"), 0, "allow", ""},
		{copilotHarness{}, `{"toolName":"bash","toolArgs":{"command":"git status"},"cwd":"/tmp"}`, 0, "allow", ""},
		{copilotHarness{}, bash("git reset --hard"), 2, "deny", deny},
		{copilotHarness{}, bash("git push"), 2, "deny", ask},
		{copilotHarness{}, bash("git fetch"), 2, "deny", copilotNoRule + "no rule matches: git fetch"},
		{copilotHarness{}, `{"toolName":"view","toolArgs":{"file_path":"/x"},"cwd":"/tmp"}`, 0, "", ""},
		{copilotHarness{}, `{not json`, 2, "deny", ""},
	} {
		if got := f.hook(c.h, c.in); got.rc != c.rc || got.decision != c.decision || !strings.HasSuffix(got.reason, c.reason) || c.decision == "" && got.raw != "" {
			t.Errorf("%T %s: got %+v, want %d %s %q", c.h, c.in, got, c.rc, c.decision, c.reason)
		}
	}
}

func TestHookAutomode(t *testing.T) {
	f := newHook(t, "returntype automode\nallow git status ANY\nask rm HAS -rf\nallow rm ANY\ndeny git push ANY\n", "")
	f.Exe("rm")
	for command, want := range map[string]string{"git status": "allow", "git log": "", "git push": "deny", "rm -rf /tmp/x": "ask"} {
		if got := f.hook(claudeHarness{}, hookPayload(t, command, "/tmp", "")); got.decision != want || want == "" && (got.raw != "defer" || got.rc != 0) {
			t.Errorf("%s: %+v, want %q", command, got, want)
		}
	}
}

func TestHookDefaultDeny(t *testing.T) {
	for _, mode := range []string{"decision", "automode"} {
		f := newHook(t, "returntype "+mode+"\nask git push ANY\n", "default deny\n")
		for _, c := range []struct {
			h    Harness
			rc   int
			asks string
		}{{claudeHarness{}, 2, "ask"}, {codexHarness{}, 0, "deny"}, {copilotHarness{}, 2, "deny"}} {
			got := f.hook(c.h, hookPayload(t, "git fetch", f.Proj, f.Proj))
			if got.rc != c.rc || got.decision != "deny" || !strings.HasPrefix(got.reason, "no rule matches: git fetch — this project denies") {
				t.Errorf("%T, %s, unmatched: %+v", c.h, mode, got)
			}
			if got := f.hook(c.h, hookPayload(t, "git push", f.Proj, f.Proj)); got.decision != c.asks {
				t.Errorf("%T, %s, ask rule: %+v", c.h, mode, got)
			}
		}
		view := `{"toolName":"view","toolArgs":{"file_path":"/x"},"cwd":"` + f.Proj + `"}`
		if got := f.hook(copilotHarness{}, view); got.rc != 0 || got.raw != "" {
			t.Errorf("%s: a tool without a policy must defer: %+v", mode, got)
		}
	}
}

func TestHookPreflightDenies(t *testing.T) {
	for name, breakIt := range map[string]func(f *fixture){
		"no home directory": func(f *fixture) {
			testenv.Swap(f.T, &hookRootFn, func() string { return "" })
			testenv.WriteFile(f.T, f.Proj, "global/rules", f.Expand("sandbox dangerously-none\ntrust $BIN\nallow git ANY\n"))
		},
		"no log directory": func(f *fixture) { f.Setenv("HOME", testenv.WriteFile(f.T, f.TempDir(), "home", "x")) },
		"writable store": func(f *fixture) {
			testenv.NeedsNonRoot(f.T)
			testenv.Chmod(f.T, 0o755, gate.AttestDirIn(f.Root))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHook(t, "allow git status ANY\n", "")
			breakIt(f)
			for h, rc := range map[Harness]int{claudeHarness{}: 2, codexHarness{}: 0, copilotHarness{}: 2} {
				if got := f.hook(h, hookPayload(t, "git status", "/tmp", "")); got.rc != rc || got.decision != "deny" {
					t.Errorf("%T: %+v, want rc %d and a deny", h, got, rc)
				}
			}
		})
	}
}

func TestProjectDirSource(t *testing.T) {
	env := hookEnv{workingDir: "/wd", claudeProjectDir: "/env"}
	for _, c := range []struct {
		name string
		h    Harness
		raw  string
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
	} {
		in, err := c.h.Parse([]byte(`{"tool_name":"Bash","tool_input":{"command":"ls"},"cwd":"/cwd"` + c.raw + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := c.h.ProjectDir(in, env); got != c.want {
			t.Errorf("%s: project dir = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProjectTierFollowsProjectDir(t *testing.T) {
	f := newHook(t, "allow git log ANY\nallow git status ANY\n", "deny git log ANY\n")
	other := t.TempDir()
	cwds := []string{f.Proj, filepath.Join(f.Proj, "src"), filepath.Join(f.Proj, ".claude", "worktrees", "x"), t.TempDir()}
	for _, cwd := range cwds[1:] {
		testenv.WriteFile(t, cwd, ".shizo", "deny git status ANY\nallow git fetch ANY\n")
	}
	for _, h := range []struct {
		name    string
		h       Harness
		env, wd string
		sent    string
	}{
		{"claude", claudeHarness{}, f.Proj, other, ""},
		{"pi and opencode", claudeHarness{}, other, other, f.Proj},
		{"codex", codexHarness{}, other, f.Proj, ""},
	} {
		t.Setenv("CLAUDE_PROJECT_DIR", h.env)
		t.Chdir(h.wd)
		for _, cwd := range cwds {
			for command, want := range map[string]string{
				"git log":    "denied by rule: deny git log ANY",
				"git status": `"permissionDecision":"allow"`,
				"git fetch":  "no rule matches: git fetch",
			} {
				if got := f.hook(h.h, hookPayload(t, command, cwd, h.sent)); !strings.Contains(got.raw, want) {
					t.Errorf("%s in %s, %s: want %q, got %s", h.name, cwd, command, want, got.raw)
				}
			}
		}
	}

	t.Setenv("CLAUDE_PROJECT_DIR", other)
	t.Chdir(other)
	if got := f.hook(copilotHarness{}, hookPayload(t, "git log", f.Proj, "")); got.reason != "denied by rule: deny git log ANY" {
		t.Errorf("copilot: %+v", got)
	}
}

func TestCwdKeepsItsJobs(t *testing.T) {
	f := newHook(t, "project-trust under-cwd\nallow git status ANY\nallow tool ANY\n", "trust bin\ntrust src/tools\n")
	src := filepath.Join(f.Proj, "src")
	for _, d := range []string{"bin", "src/bin", "src/tools"} {
		testenv.WriteExe(t, filepath.Join(f.Proj, d), "tool")
	}
	const outsideTmp = "/work/proj"
	for _, c := range []struct{ command, cwd, projectDir, want string }{
		{"bin/tool", f.Proj, f.Proj, "allow"},
		{f.Proj + "/bin/tool", src, f.Proj, "allow"},
		{"bin/tool", src, f.Proj, "deny"},
		{"tools/tool", src, f.Proj, "allow"},
		{"src/tools/tool", src, f.Proj, "deny"},
		{"git status > out", outsideTmp + "/src", outsideTmp, "allow"},
		{"git status > " + outsideTmp + "/out", outsideTmp + "/src", outsideTmp, "deny"},
		{"git status > ../out", outsideTmp + "/src", outsideTmp, "deny"},
	} {
		if got := f.hook(claudeHarness{}, hookPayload(t, c.command, c.cwd, c.projectDir)); got.decision != c.want {
			t.Errorf("%s in %s: want %s, got %+v", c.command, c.cwd, c.want, got)
		}
	}
}

func TestUnusableProjectDirDenies(t *testing.T) {
	const payload = `{"tool_name":"Bash","tool_input":{"command":"git status"}%s}`
	const cwd = `,"cwd":"/tmp"`
	f := newHook(t, "allow git status ANY\n", "")
	for _, c := range []struct {
		name, fields, env string
		h                 Harness
	}{
		{"claude missing", cwd, "", claudeHarness{}},
		{"claude relative", cwd, "proj", claudeHarness{}},
		{"plugin empty", cwd + `,"project_dir":""`, "/tmp", claudeHarness{}},
		{"plugin null", cwd + `,"project_dir":null`, "/tmp", claudeHarness{}},
		{"plugin relative", cwd + `,"project_dir":"proj"`, "/tmp", claudeHarness{}},
		{"copilot missing", ``, "/tmp", copilotHarness{}},
		{"copilot empty", `,"cwd":""`, "/tmp", copilotHarness{}},
		{"copilot relative", `,"cwd":"proj"`, "/tmp", copilotHarness{}},
	} {
		t.Setenv("CLAUDE_PROJECT_DIR", c.env)
		got := f.hook(c.h, fmt.Sprintf(payload, c.fields))
		if got.rc != 2 || got.decision != "deny" {
			t.Errorf("%s: %+v, want rc 2 and a deny", c.name, got)
		}
		for _, want := range []string{"project directory", "shizo install pi-extension", "shizo install opencode-plugin"} {
			if !strings.Contains(got.reason, want) {
				t.Errorf("%s: reason lacks %q: %s", c.name, want, got.reason)
			}
		}
	}

	t.Run("codex missing", func(t *testing.T) {
		gone := filepath.Join(t.TempDir(), "gone")
		if err := os.Mkdir(gone, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(gone)
		if err := os.Remove(gone); err != nil {
			t.Fatal(err)
		}
		_, err := os.Getwd()
		testenv.Needs(t, err != nil, "this system still resolves a deleted directory")
		got := f.hook(codexHarness{}, fmt.Sprintf(payload, cwd))
		if got.rc != 0 || got.decision != "deny" || !strings.Contains(got.reason, "project directory") {
			t.Errorf("%+v, want rc 0 and a deny naming the project directory", got)
		}
	})
}

func TestPasswdHookRoot(t *testing.T) {
	if root := passwdHookRoot(); !filepath.IsAbs(root) || !strings.HasSuffix(root, "/.shizo") {
		t.Errorf("passwdHookRoot = %q, want an absolute path to .shizo", root)
	}
}

func BenchmarkHook(b *testing.B) {
	rules, err := os.ReadFile("../conf/global-rules.starter")
	if err != nil {
		b.Fatal(err)
	}
	root := b.TempDir()
	b.Setenv("HOME", root)
	b.Setenv("CLAUDE_PROJECT_DIR", b.TempDir())
	oldRoot := hookRootFn
	hookRootFn = func() string { return root }
	b.Cleanup(func() { hookRootFn = oldRoot })
	rules = bytes.Replace(rules, []byte("\nsandbox nono\n"), []byte("\nsandbox dangerously-none\n"), 1)
	if err := os.Mkdir(filepath.Join(root, "global"), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "global", "rules"), rules, 0o644); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for b.Loop() {
		var out bytes.Buffer
		runHarness(claudeHarness{}, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"echo ok"},"cwd":"/tmp"}`), &out)
		if !strings.Contains(out.String(), `"allow"`) {
			b.Fatal(out.String())
		}
	}
}
