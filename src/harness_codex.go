package main

import (
	"io"

	"shizo/src/gate"
)

type codexHarness struct{ snakeInput }

// Codex starts the hook in the session directory; the payload cwd follows the
// agent's per-call workdir (docs/CODEX.md).
func (codexHarness) ProjectDir(_ hookInput, env hookEnv) string { return env.workingDir }

// Codex blocks only on a parsed deny with a reason (exit 0 + JSON) or exit 2 with
// a non-empty stderr reason; everything else, "ask" included, lets the tool call
// proceed (docs/CODEX.md).
func (codexHarness) Emit(w io.Writer, in hookInput, _ *gate.Config, outcome gate.Outcome) int {
	out := map[string]any{"hookEventName": "PreToolUse"}
	if outcome.Kind == gate.KindAllow {
		out["permissionDecision"] = "allow"
		// Codex rejects an allow without updatedInput (docs/CODEX.md).
		out["updatedInput"] = map[string]any{"command": in.ToolInput.Command}
	} else {
		out["permissionDecision"] = "deny"
		out["permissionDecisionReason"] = denyReason(outcome, "Codex has no ask")
	}
	emitJSON(w, map[string]any{"hookSpecificOutput": out})
	return 0
}
