package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An individual append failure after the preflight passed must not alter the
// verdict (EVALUATION.md: logging is best effort once the dir is usable).
func TestAppendFailureDoesNotChangeDecision(t *testing.T) {
	setupRun(t, "allow git status ANY\n")
	logs := filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	// Make the daily log path a directory: the preflight probe (shizo.log)
	// still passes, but the append to the daily file fails.
	if err := os.Mkdir(filepath.Join(logs, time.Now().Format("2006-01-02")+".jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc, out := runWith(t, `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/tmp"}`)
	if rc != 0 || decisionOf(t, out) != "allow" {
		t.Errorf("append failure changed decision: rc=%d out=%s", rc, out)
	}
}

// The decision log records cwd and the project directory (§4.3); a value the
// hook does not know yields no key.
func TestLogLineRecordsDirs(t *testing.T) {
	cases := []struct {
		name, in, env string
		wantCwd       any // nil = key absent
		wantProject   any
		wantDecision  string
	}{
		{"both known", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/work/proj/src","session_id":"s1"}`, "/work/proj", "/work/proj/src", "/work/proj", "allow"},
		{"cwd absent", `{"tool_name":"Bash","tool_input":{"command":"git status"},"session_id":"s1"}`, "/work/proj", nil, "/work/proj", "allow"},
		{"project absent", `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"/work/proj","session_id":"s1"}`, "", "/work/proj", nil, "deny"},
		{"malformed command", `{"tool_name":"Bash","tool_input":{"command":""},"cwd":"/work/proj","session_id":"s1"}`, "/work/proj", "/work/proj", "/work/proj", "deny"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupRun(t, "allow git status ANY\n")
			t.Setenv("CLAUDE_PROJECT_DIR", c.env)
			runWith(t, c.in)
			path := filepath.Join(os.Getenv("HOME"), ".shizo", "logs", time.Now().Format("2006-01-02")+".jsonl")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var line map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(b), &line); err != nil {
				t.Fatalf("bad log line %q: %v", b, err)
			}
			if got := line["cwd"]; got != c.wantCwd {
				t.Errorf("cwd = %v, want %v; line=%s", got, c.wantCwd, b)
			}
			if got := line["project_dir"]; got != c.wantProject {
				t.Errorf("project_dir = %v, want %v; line=%s", got, c.wantProject, b)
			}
			if line["session_id"] != "s1" || line["decision"] != c.wantDecision {
				t.Errorf("existing fields changed: %s", b)
			}
		})
	}
}
