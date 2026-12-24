package main

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestGate(t *testing.T) {
	answer := func(decision string) string {
		return `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"` + decision + `","permissionDecisionReason":"ok"}}`
	}
	const denied = `"permissionDecision":"deny"`
	for _, c := range []struct {
		name, stub string // no stub is no binary
		home       string // a file blocks the log directory
		rc         int
		want       string
		exact      bool
	}{
		{"missing binary", "", "", 2, denied, false},
		{"empty stdout", "exit 0", "", 2, denied, false},
		{"garbage", "echo hello world", "", 2, denied, false},
		{"defer", "printf defer", "", 0, "", true},
		{"allow", "printf '%s' '" + answer("allow") + "'", "", 0, answer("allow"), true},
		{"deny", "printf '%s' '" + answer("deny") + "'; exit 2", "", 2, answer("deny"), true},
		{"allow, but another exit code", "printf '%s' '" + answer("allow") + "'; exit 3", "", 2, denied, false},
		{"unwritable log directory", "printf '%s' '" + answer("allow") + "'", ".shizo", 2, "not writable", false},
	} {
		engine, home := t.TempDir(), t.TempDir()
		gate := writeFile(t, engine, "shizo.sh", string(embeddedWrapper))
		if c.stub != "" {
			mkExe(t, engine, "shizo")
			writeFile(t, engine, "shizo", "#!/bin/sh\n"+c.stub+"\n")
		}
		if c.home != "" {
			writeFile(t, home, c.home, "x")
		}
		cmd := exec.Command("/bin/sh", gate)
		cmd.Env = []string{"HOME=" + home, "PATH=/bin:/usr/bin"}
		cmd.Stdin = strings.NewReader(`{"tool_input":{"command":"git status"}}`)
		var out bytes.Buffer
		cmd.Stdout = &out
		var exit *exec.ExitError
		if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		got := out.String()
		if rc := cmd.ProcessState.ExitCode(); rc != c.rc || !strings.Contains(got, c.want) || c.exact && got != c.want ||
			rc == 2 && !strings.Contains(got, denied) {
			t.Errorf("%s: rc=%d, want %d; out=%q, want %q", c.name, rc, c.rc, got, c.want)
		}
	}
}
