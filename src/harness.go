package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type Harness interface {
	Parse(raw []byte) (hookInput, error)
	// Falling back to in.Cwd drops the project's denies unless the harness fixes it
	// to the session directory (docs/ARCHITECTURE.md "Assumptions").
	ProjectDir(in hookInput, env hookEnv) string
	Handles(in hookInput) bool
	Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int
}

var harnesses = map[string]Harness{
	"pretooluse": claudeHarness{},
	"codex":      codexHarness{},
	"copilot":    copilotHarness{},
}

// snakeInput is the payload Claude Code and Codex send.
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
		return h.Emit(stdout, in, nil, Outcome{kindDeny, "cannot determine home directory for rules"})
	}
	if reason := probeLogDir(); reason != "" {
		return h.Emit(stdout, in, nil, Outcome{kindDeny, reason})
	}

	projectDir := h.ProjectDir(in, currentHookEnv())
	cfg := loadPolicy(root, projectDir)

	var outcome Outcome
	var logs []cmdLog
	switch {
	case inErr != nil:
		outcome = Outcome{kindDeny, inErr.Error()}
	case !h.Handles(in):
		outcome = Outcome{kindUndecided, "no shizo policy for tool: " + in.ToolName}
	default:
		outcome, logs = decide(in.ToolInput.Command, in.Cwd, cfg, currentEnviron())
	}

	logDecision(in, projectDir, outcome, logs, cfg.ignoredTexts())
	return h.Emit(stdout, in, cfg, outcome)
}

// denyReason explains a deny to a harness without a usable ask. The harness must
// get a reason, or it may let the tool call proceed.
func (o Outcome) denyReason(noAsk string) string {
	switch {
	case o.Kind == kindAsk:
		return "shizo asks for confirmation, but " + noAsk + " — denied instead: " + o.Reason
	case o.Kind == kindUndecided:
		return "no allow rule matched, and " + noAsk + " — denied instead: " + o.Reason
	case strings.TrimSpace(o.Reason) == "":
		return "denied by shizo"
	}
	return o.Reason
}

func (cfg *config) defers(o Outcome) bool {
	return cfg != nil && cfg.returnMode == "automode" && o.Kind == kindUndecided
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
