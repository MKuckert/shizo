package main

import (
	"encoding/json"
	"io"
	"strings"
)

type codexHarness struct{}

func (codexHarness) Name() string { return "codex" }

func (codexHarness) Parse(raw []byte) (hookInput, string) {
	return parseSnakeInput(raw)
}

// Codex starts the hook in the session directory; the payload cwd follows the
// agent's per-call workdir (docs/CODEX.md).
func (codexHarness) ProjectDir(_ hookInput, env hookEnv) string { return env.workingDir }

func (codexHarness) Handles(hookInput) bool { return true }

// Codex blocks only on a parsed deny (exit 0 + JSON) or exit 2 with a non-empty
// stderr reason; everything else, "ask" included, lets the tool call proceed
// (docs/CODEX.md).
func (codexHarness) Emit(w io.Writer, in hookInput, cfg *config, outcome Outcome) int {
	hs := map[string]any{"hookEventName": "PreToolUse"}
	switch outcome.Kind {
	case kindAllow:
		hs["permissionDecision"] = "allow"
		// Codex rejects an allow without updatedInput (docs/CODEX.md).
		hs["updatedInput"] = map[string]any{"command": in.ToolInput.Command}
	default:
		hs["permissionDecision"] = "deny"
		reason := codexDenyReason(outcome)
		// Codex rejects a deny without a reason and lets the tool call proceed.
		if strings.TrimSpace(reason) == "" {
			reason = "denied by shizo"
		}
		hs["permissionDecisionReason"] = reason
	}
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": hs})
	w.Write(b)
	return 0
}

func codexDenyReason(outcome Outcome) string {
	switch outcome.Kind {
	case kindAsk:
		return "shizo asks for confirmation, but Codex has no ask — denied instead: " + outcome.Reason
	case kindUndecided:
		return "no allow rule matched, and Codex has no ask — denied instead: " + outcome.Reason
	default:
		return outcome.Reason
	}
}
