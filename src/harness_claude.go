package main

import (
	"fmt"
	"io"
)

const wrapperDeferSentinel = "defer"

type claudeHarness struct{ snakeInput }

// The pi and OpenCode plugins share this event and may inherit a
// CLAUDE_PROJECT_DIR from an outer Claude Code session (docs/CLAUDE_CODE_HOOKS.md).
func (claudeHarness) ProjectDir(in hookInput, env hookEnv) string {
	if in.ProjectDir.set {
		return in.ProjectDir.value
	}
	return env.claudeProjectDir
}

func (claudeHarness) Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int {
	if defers(cfg, outcome) {
		fmt.Fprint(w, wrapperDeferSentinel)
		return 0
	}
	emitJSON(w, map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       outcome.Kind.String(),
			"permissionDecisionReason": outcome.Reason,
		},
	})
	if outcome.Kind == kindDeny {
		return 2
	}
	return 0
}
