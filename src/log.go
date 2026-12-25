package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type cmdLog struct {
	Argv     []string `json:"argv"`
	Resolved string   `json:"resolved,omitempty"`
	Decision string   `json:"decision"`
	Rule     string   `json:"rule,omitempty"`
	StdinFed bool     `json:"stdin_fed,omitempty"`

	cmd     extractedCmd
	kind    OutcomeKind
	reasons []segmentReason
}

type logLine struct {
	Ts         string   `json:"ts"`
	SessionID  string   `json:"session_id"`
	Cwd        string   `json:"cwd,omitempty"`
	ProjectDir string   `json:"project_dir,omitempty"`
	Command    string   `json:"command"`
	Commands   []cmdLog `json:"commands"`
	Decision   string   `json:"decision"`
	Reason     string   `json:"reason"`
	Ignored    []string `json:"ignored_directives,omitempty"`
}

func newLogLine(in hookInput, projectDir string, outcome Outcome, cmds []cmdLog, ignored []string) logLine {
	if cmds == nil {
		cmds = []cmdLog{}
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
	if b, err := json.Marshal(newLogLine(in, projectDir, outcome, cmds, ignored)); err == nil {
		appendLog(logDir(), time.Now().Format("2006-01-02")+".jsonl", append(b, '\n'))
	}
}

func appendLog(dir, name string, line []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}
