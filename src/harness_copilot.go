package main

import (
	"encoding/json"
	"io"
	"strings"
)

type copilotHarness struct{}

func (copilotHarness) Name() string { return "copilot" }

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

func (copilotHarness) Parse(raw []byte) (hookInput, string) {
	var r copilotRaw
	if err := json.Unmarshal(raw, &r); err != nil {
		return hookInput{}, "malformed hook input: " + err.Error()
	}
	in := hookInput{}
	in.Cwd = r.Cwd
	in.ProjectDir = r.ProjectDir
	if r.SessionCamel != "" {
		in.SessionID = r.SessionCamel
	} else {
		in.SessionID = r.SessionID
	}
	if r.ToolSnake != "" {
		in.ToolName = r.ToolSnake
	} else {
		in.ToolName = r.ToolName
	}
	if in.ToolName == "" {
		return in, "missing tool name"
	}
	if !isBashTool(in.ToolName) {
		return in, ""
	}
	var args json.RawMessage
	if len(r.InputRaw) > 0 {
		args = r.InputRaw
	} else {
		args = r.ToolArgs
	}
	cmd, err := commandFromArgs(args)
	if err != "" {
		return in, err
	}
	in.ToolInput.Command = cmd
	if strings.TrimSpace(cmd) == "" {
		return in, "empty command"
	}
	return in, ""
}

// Copilot starts every command in the session directory (docs/COPILOT.md).
func (copilotHarness) ProjectDir(in hookInput, _ hookEnv) string { return in.Cwd }

func isBashTool(name string) bool {
	return strings.EqualFold(name, "bash")
}

func commandFromArgs(raw json.RawMessage) (string, string) {
	raw = trimJSONSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	switch raw[0] {
	case '{':
		var args struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", "malformed tool args: " + err.Error()
		}
		return args.Command, ""
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", "malformed tool args: " + err.Error()
		}
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "{") {
			var args struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal([]byte(s), &args); err != nil {
				return "", "malformed tool args: " + err.Error()
			}
			return args.Command, ""
		}
		return s, ""
	default:
		return "", "malformed tool args: expected an object or a string"
	}
}

func trimJSONSpace(raw json.RawMessage) json.RawMessage {
	return json.RawMessage(strings.TrimSpace(string(raw)))
}

func (copilotHarness) Handles(in hookInput) bool { return isBashTool(in.ToolName) }

func (copilotHarness) Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int {
	// Empty output defers to Copilot's own permission flow (docs/COPILOT.md).
	if outcome.Kind == kindUndecided && !isBashTool(in.ToolName) {
		return 0
	}
	if cfg != nil && cfg.returnMode == "automode" && outcome.Kind == kindUndecided {
		return 0
	}
	switch outcome.Kind {
	case kindAllow:
		w.Write([]byte(`{"permissionDecision":"allow"}`))
		return 0
	default:
		reason := copilotDenyReason(outcome)
		if strings.TrimSpace(reason) == "" {
			reason = "denied by shizo"
		}
		b, _ := json.Marshal(map[string]any{
			"permissionDecision":       "deny",
			"permissionDecisionReason": reason,
		})
		w.Write(b)
		// Copilot merges the stdout JSON into the exit-2 deny (docs/COPILOT.md).
		return 2
	}
}

func copilotDenyReason(outcome Outcome) string {
	switch outcome.Kind {
	case kindAsk:
		return "shizo asks for confirmation, but Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: " + outcome.Reason
	case kindUndecided:
		return "no allow rule matched, and Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: " + outcome.Reason
	default:
		return outcome.Reason
	}
}
