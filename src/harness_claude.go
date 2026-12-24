package main

import (
	"encoding/json"
	"fmt"
	"io"
)

const wrapperDeferSentinel = "defer"

type claudeHarness struct{}

func (claudeHarness) Name() string { return "pretooluse" }

func (claudeHarness) Parse(raw []byte) (hookInput, string) {
	return parseSnakeInput(raw)
}

// The pi and OpenCode plugins share this event and may inherit a
// CLAUDE_PROJECT_DIR from an outer Claude Code session (docs/CLAUDE_CODE_HOOKS.md).
func (claudeHarness) ProjectDir(in hookInput, env hookEnv) string {
	if in.ProjectDir.set {
		return in.ProjectDir.value
	}
	return env.claudeProjectDir
}

func (claudeHarness) Handles(hookInput) bool { return true }

func (claudeHarness) Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int {
	if cfg != nil && cfg.returnMode == "automode" && outcome.Kind == kindUndecided {
		fmt.Fprint(w, wrapperDeferSentinel)
		return 0
	}
	obj := map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       outcome.Kind.String(),
			"permissionDecisionReason": outcome.Reason,
		},
	}
	b, _ := json.Marshal(obj)
	w.Write(b)
	if outcome.Kind == kindDeny {
		return 2
	}
	return 0
}
