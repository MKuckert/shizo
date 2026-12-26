package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"shizo/src/gate"
)

type Harness interface {
	Parse(raw []byte) (hookInput, error)
	// Falling back to in.Cwd drops the project's denies unless the harness fixes it
	// to the session directory (docs/ARCHITECTURE.md "Assumptions").
	ProjectDir(in hookInput, env hookEnv) string
	Handles(in hookInput) bool
	Emit(w io.Writer, in hookInput, cfg *gate.Config, outcome gate.Outcome) int
}

var harnesses = map[string]Harness{
	"pretooluse": claudeHarness{},
	"codex":      codexHarness{},
	"copilot":    copilotHarness{},
}

type snakeInput struct{}

func (snakeInput) Parse(raw []byte) (hookInput, error) {
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, fmt.Errorf("malformed hook input: %w", err)
	}
	return in, in.requireCommand()
}

func (snakeInput) Handles(hookInput) bool { return true }

func (in hookInput) requireCommand() error {
	if strings.TrimSpace(in.ToolInput.Command) == "" {
		return errors.New("empty command")
	}
	return nil
}

func runHarness(h Harness, stdin io.Reader, stdout io.Writer) int {
	raw, _ := io.ReadAll(stdin)
	in, inErr := h.Parse(raw)

	root := hookRootFn()
	if root == "" {
		return h.Emit(stdout, in, nil, gate.Outcome{Kind: gate.KindDeny, Reason: "cannot determine home directory for rules"})
	}
	if reason := probeLogDir(); reason != "" {
		return h.Emit(stdout, in, nil, gate.Outcome{Kind: gate.KindDeny, Reason: reason})
	}

	projectDir := h.ProjectDir(in, currentHookEnv())
	cfg := gate.LoadPolicy(root, projectDir)

	var outcome gate.Outcome
	var logs []gate.CmdLog
	switch {
	case inErr != nil:
		outcome = gate.Outcome{Kind: gate.KindDeny, Reason: inErr.Error()}
	case !h.Handles(in):
		outcome = gate.Outcome{Kind: gate.KindUndecided, Reason: "no shizo policy for tool: " + in.ToolName}
	default:
		outcome, logs = gate.Decide(in.ToolInput.Command, in.Cwd, cfg, gate.CurrentEnviron())
	}

	logDecision(in, projectDir, outcome, logs, cfg.IgnoredTexts())
	return h.Emit(stdout, in, cfg, outcome)
}

// A harness may let the tool call proceed on a deny without a reason
// (docs/CODEX.md "Decisions").
func denyReason(o gate.Outcome, noAsk string) string {
	switch {
	case o.Kind == gate.KindAsk:
		return "shizo asks for confirmation, but " + noAsk + " — denied instead: " + o.Reason
	case o.Kind == gate.KindUndecided:
		return "no allow rule matched, and " + noAsk + " — denied instead: " + o.Reason
	case strings.TrimSpace(o.Reason) == "":
		return "denied by shizo"
	}
	return o.Reason
}

func defers(cfg *gate.Config, o gate.Outcome) bool {
	return cfg != nil && cfg.ReturnMode == "automode" && o.Kind == gate.KindUndecided
}

func emitJSON(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	w.Write(b)
}

type hookInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	Cwd        string    `json:"cwd"`
	ProjectDir optString `json:"project_dir"`
	SessionID  string    `json:"session_id"`
}

type optString struct {
	set   bool
	value string
}

func (o *optString) UnmarshalJSON(b []byte) error {
	*o = optString{set: true}
	return json.Unmarshal(b, &o.value)
}

func probeLogDir() string {
	dir := logDir()
	if err := appendLog(dir, "shizo.log", nil); err != nil {
		return fmt.Sprintf("shizo: log directory %s is not writable, so decisions cannot be logged. Add a nono write grant for it (or fix its permissions). Refusing to run unlogged.", dir)
	}
	return ""
}

var hookRootFn = passwdHookRoot

func passwdHookRoot() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return filepath.Join(u.HomeDir, ".shizo")
}

type hookEnv struct {
	workingDir       string
	claudeProjectDir string
}

func currentHookEnv() hookEnv {
	wd, _ := os.Getwd()
	return hookEnv{workingDir: wd, claudeProjectDir: os.Getenv("CLAUDE_PROJECT_DIR")}
}
