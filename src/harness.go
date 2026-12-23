package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A Harness adapts shizo's harness-agnostic decision pipeline to one coding
// agent: Parse maps the agent's raw hook input to shizo's canonical form, and
// Emit writes the agent's decision envelope from the outcome. decide() never
// learns about a harness; adapters wrap it (docs/ARCHITECTURE.md).
type Harness interface {
	// Name is the CLI event name (shizo hook <name>).
	Name() string
	// Parse maps raw hook input to canonical form. A non-empty reason is a
	// malformed-input deny; decide() is not run for it.
	Parse(raw []byte) (hookInput, string)
	// ProjectDir names the session's project directory, which selects the
	// project tier; in.Cwd may be elsewhere (docs/ARCHITECTURE.md). The caller
	// denies when the result is empty or relative, so never fall back to in.Cwd
	// unless the harness fixes it to the session directory.
	ProjectDir(in hookInput, env hookEnv) string
	// Handles reports whether shizo has a policy for this input. A harness
	// that only gates bash commands reports false for other tools, and the
	// pipeline defers to the agent's own permission flow.
	Handles(in hookInput) bool
	// Emit writes the harness-specific decision envelope for outcome to w and
	// returns the process exit code (0 = allow/ask, 2 = deny). cfg is nil only
	// on the unresolvable-home path (runHarness denied there already); treat a
	// nil cfg as not-automode.
	Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int
}

// harnesses maps CLI event names to adapters. Adding a harness means adding
// an adapter file and an entry here (docs/ARCHITECTURE.md).
var harnesses = map[string]Harness{
	"pretooluse": claudeHarness{},
	"codex":      codexHarness{},
	"copilot":    copilotHarness{},
}

func harnessByName(name string) (Harness, bool) {
	h, ok := harnesses[name]
	return h, ok
}

// parseSnakeInput reads the Claude-format hook JSON (§2 step 1): tool_name,
// tool_input.command, cwd, project_dir, session_id. Codex's PreToolUse payload
// and copilot's PascalCase (VS Code) payload share this shape. Returns a deny
// reason for malformed JSON or a missing/empty command.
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

// runHarness is the shared hook pipeline: read stdin, parse with the adapter,
// evaluate, log, emit. This is the only mode that logs (see $SHIZO_DIR/logs).
func runHarness(h Harness, stdin io.Reader, stdout io.Writer) int {
	raw, _ := io.ReadAll(stdin)
	in, inErr := h.Parse(raw)

	root := hookRootFn()
	if root == "" {
		// Return the adapter's exit code, not a hardcoded 2: Codex blocks only
		// on a parsed deny (exit 0 + JSON) or exit 2 with a non-empty stderr
		// reason, so a bare 2 here would fail open (docs/CODEX.md).
		return h.Emit(stdout, in, nil, Outcome{kindDeny, "cannot determine home directory for rules"})
	}

	// No decision may run unlogged (§4.3): the direct entrypoints (shizo hook
	// codex/copilot) skip shizo.sh's writable-log preflight, so run it here.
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

	logDecision(in, projectDir, outcome, logs, cfg.ignoredTexts()) // best effort; never changes the decision
	return h.Emit(stdout, in, cfg, outcome)
}

type hookInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	Cwd        string    `json:"cwd"`
	ProjectDir optString `json:"project_dir"` // sent by the pi and OpenCode plugins
	SessionID  string    `json:"session_id"`
}

// optString tells an absent field from one that is empty or null: a present but
// unusable project_dir must deny, not fall through to another source.
type optString struct {
	set   bool
	value string
}

func (o *optString) UnmarshalJSON(b []byte) error {
	*o = optString{set: true}
	return json.Unmarshal(b, &o.value)
}

// probeLogDir mirrors shizo.sh's writable-log preflight for the direct hook
// entrypoints that skip the wrapper: no decision may run unlogged (§4.3). It
// returns a deny reason when the log dir cannot be created or probed.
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
