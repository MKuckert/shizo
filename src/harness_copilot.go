package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type copilotHarness struct{}

// Copilot's native payload is camelCase, its PascalCase PreToolUse payload
// snake_case (docs/COPILOT.md).
type copilotRaw struct {
	ToolName     string          `json:"toolName"`
	ToolArgs     json.RawMessage `json:"toolArgs"`
	ToolSnake    string          `json:"tool_name"`
	InputRaw     json.RawMessage `json:"tool_input"`
	Cwd          string          `json:"cwd"`
	ProjectDir   optString       `json:"project_dir"`
	SessionID    string          `json:"session_id"`
	SessionCamel string          `json:"sessionId"`
}

func (copilotHarness) Parse(raw []byte) (hookInput, error) {
	var r copilotRaw
	if err := json.Unmarshal(raw, &r); err != nil {
		return hookInput{}, fmt.Errorf("malformed hook input: %w", err)
	}
	in := hookInput{
		ToolName:   cmp.Or(r.ToolSnake, r.ToolName),
		Cwd:        r.Cwd,
		ProjectDir: r.ProjectDir,
		SessionID:  cmp.Or(r.SessionCamel, r.SessionID),
	}
	if in.ToolName == "" {
		return in, errors.New("missing tool name")
	}
	if !isBashTool(in.ToolName) {
		return in, nil
	}
	args := r.InputRaw
	if len(args) == 0 {
		args = r.ToolArgs
	}
	var err error
	if in.ToolInput.Command, err = commandFromArgs(args); err != nil {
		return in, fmt.Errorf("malformed tool args: %w", err)
	}
	return in, in.requireCommand()
}

// Copilot starts every command in the session directory (docs/COPILOT.md).
func (copilotHarness) ProjectDir(in hookInput, _ hookEnv) string { return in.Cwd }

func isBashTool(name string) bool { return strings.EqualFold(name, "bash") }

// The args are an object, the object's JSON in a string, or the bare command.
func commandFromArgs(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		s = strings.TrimSpace(s)
		if !strings.HasPrefix(s, "{") {
			return s, nil
		}
		raw = json.RawMessage(s)
	}
	if raw[0] != '{' {
		return "", errors.New("expected an object or a string")
	}
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	return args.Command, nil
}

func (copilotHarness) Handles(in hookInput) bool { return isBashTool(in.ToolName) }

func (copilotHarness) Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int {
	// Empty output defers to Copilot's own permission flow (docs/COPILOT.md).
	if cfg.defers(outcome) || outcome.Kind == kindUndecided && !isBashTool(in.ToolName) {
		return 0
	}
	if outcome.Kind == kindAllow {
		io.WriteString(w, `{"permissionDecision":"allow"}`)
		return 0
	}
	emitJSON(w, map[string]any{
		"permissionDecision":       "deny",
		"permissionDecisionReason": outcome.denyReason("Copilot auto-approves ask (github/copilot-cli#3590)"),
	})
	// Copilot merges the stdout JSON into the exit-2 deny (docs/COPILOT.md).
	return 2
}
