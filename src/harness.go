package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Harness interface {
	Name() string
	Parse(raw []byte) (hookInput, string)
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

func harnessByName(name string) (Harness, bool) {
	h, ok := harnesses[name]
	return h, ok
}

func parseSnakeInput(raw []byte) (hookInput, string) {
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, "malformed hook input: " + err.Error()
	}
	if strings.TrimSpace(in.ToolInput.Command) == "" {
		return in, "empty command"
	}
	return in, ""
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

	var (
		outcome Outcome
		logs    []cmdLog
	)
	switch {
	case inErr != "":
		outcome = Outcome{kindDeny, inErr}
	case !h.Handles(in):
		outcome = Outcome{kindUndecided, "no shizo policy for tool: " + in.ToolName}
	default:
		outcome, logs = decide(in.ToolInput.Command, in.Cwd, cfg, currentEnviron())
	}

	logDecision(in, projectDir, outcome, logs, cfg.ignoredTexts())
	return h.Emit(stdout, in, cfg, outcome)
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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Sprintf("shizo: log directory %s is not writable, so decisions cannot be logged. Add a nono write grant for it (or fix its permissions). Refusing to run unlogged.", dir)
	}
	f, err := os.OpenFile(filepath.Join(dir, "shizo.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Sprintf("shizo: log directory %s is not writable, so decisions cannot be logged. Add a nono write grant for it (or fix its permissions). Refusing to run unlogged.", dir)
	}
	f.Close()
	return ""
}
