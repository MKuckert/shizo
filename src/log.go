package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Decision log (§4.3). logDecision runs after the decision and never changes it;
// decide fills cmdLog and builds the reason text of an ask or a deny from reasons.

type cmdLog struct {
	Argv     []string `json:"argv"`
	Resolved string   `json:"resolved,omitempty"`
	Decision string   `json:"decision"`
	Rule     string   `json:"rule,omitempty"`
	StdinFed bool     `json:"stdin_fed,omitempty"`

	reasons []segmentReason // why this segment asks or denies; aggregated by decide (not logged)
}

type logLine struct {
	Ts         string   `json:"ts"`
	SessionID  string   `json:"session_id"`
	Cwd        string   `json:"cwd,omitempty"`
	ProjectDir string   `json:"project_dir,omitempty"` // selects the project tier; empty = unknown
	Command    string   `json:"command"`
	Commands   []cmdLog `json:"commands"`
	Decision   string   `json:"decision"`
	Reason     string   `json:"reason"`
	Ignored    []string `json:"ignored_directives,omitempty"` // project-tier lines without effect
}

// newLogLine is the one record shape, shared by the hook's log and
// `shizo test --json`.
func newLogLine(in hookInput, projectDir string, outcome Outcome, cmds []cmdLog, ignored []string) logLine {
	if cmds == nil {
		cmds = []cmdLog{} // [] rather than null
	}
	return logLine{
		Ts:         time.Now().Format(time.RFC3339),
		SessionID:  in.SessionID,
		Cwd:        in.Cwd,
		ProjectDir: projectDir,
		Command:    in.ToolInput.Command,
		Commands:   cmds,
		Decision:   outcome.Kind.String(),
		Reason:     outcome.Reason,
		Ignored:    ignored,
	}
}

func logDecision(in hookInput, projectDir string, outcome Outcome, cmds []cmdLog, ignored []string) {
	dir := logDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	b, err := json.Marshal(newLogLine(in, projectDir, outcome, cmds, ignored))
	if err != nil {
		return
	}
	path := filepath.Join(dir, time.Now().Format("2006-01-02")+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}
