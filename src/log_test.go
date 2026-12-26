package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shizo/src/testenv"
)

func todaysLog() string { return filepath.Join(logDir(), time.Now().Format("2006-01-02")+".jsonl") }

func TestAppendFailureDoesNotChangeDecision(t *testing.T) {
	f := newHook(t, "allow git status ANY\n", "")
	if err := os.MkdirAll(todaysLog(), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := f.hook(claudeHarness{}, hookPayload(t, "git status", "/tmp", "")); got.rc != 0 || got.decision != "allow" {
		t.Errorf("append failure changed decision: %+v", got)
	}
}

func TestLogLineRecordsDirs(t *testing.T) {
	f := newHook(t, "allow git status ANY\n", "")
	for _, c := range []struct {
		name, command, cwd, env string
		wantCwd, wantProject    any
		wantDecision            string
	}{
		{"both known", "git status", `"/work/proj/src"`, "/work/proj", "/work/proj/src", "/work/proj", "allow"},
		{"cwd absent", "git status", `null`, "/work/proj", nil, "/work/proj", "allow"},
		{"project absent", "git status", `"/work/proj"`, "", "/work/proj", nil, "deny"},
		{"malformed command", "", `"/work/proj"`, "/work/proj", "/work/proj", "/work/proj", "deny"},
	} {
		t.Setenv("CLAUDE_PROJECT_DIR", c.env)
		f.hook(claudeHarness{}, `{"tool_name":"Bash","tool_input":{"command":"`+c.command+`"},"cwd":`+c.cwd+`,"session_id":"s1"}`)
		lines := strings.Split(strings.TrimSpace(testenv.ReadFile(t, todaysLog())), "\n")
		var line map[string]any
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &line); err != nil {
			t.Fatalf("bad log line: %v", err)
		}
		if line["cwd"] != c.wantCwd || line["project_dir"] != c.wantProject || line["session_id"] != "s1" ||
			line["decision"] != c.wantDecision || line["command"] != c.command {
			t.Errorf("%s: unexpected line %v", c.name, line)
		}
	}
}
