package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunHelp(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{nil, "usage: shizo [command]"},
		{[]string{"hook"}, "usage: shizo hook <event>"},
		{[]string{"validate"}, "usage: shizo validate"},
		{[]string{"attest"}, "usage: shizo attest"},
		{[]string{"add"}, "usage: shizo add"},
		{[]string{"edit"}, "usage: shizo edit"},
		{[]string{"test"}, "usage: shizo test"},
		{[]string{"selfcheck"}, "usage: shizo selfcheck"},
		{[]string{"bogus"}, "usage: shizo [command]"},
	}
	for _, c := range cases {
		var out bytes.Buffer
		rc := runHelp(c.args, &out)
		if rc != 0 {
			t.Errorf("help %v: rc=%d, want 0", c.args, rc)
		}
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("help %v: output %q missing %q", c.args, out.String(), c.want)
		}
		if strings.Contains(out.String(), "permissionDecision") {
			t.Errorf("help %v leaked a hook decision: %q", c.args, out.String())
		}
	}
}

func TestDispatchUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	stdin := strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`)
	rc := dispatch([]string{"halp"}, stdin, &out, &errb)
	if rc != 2 || !strings.Contains(errb.String(), "unknown command") {
		t.Errorf("unknown command: rc=%d err=%q out=%q", rc, errb.String(), out.String())
	}
	if strings.Contains(out.String(), "permissionDecision") {
		t.Errorf("unknown command leaked a hook decision: %q", out.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	panic("stdin was read")
}

func TestDispatchArglessNeverReadsStdin(t *testing.T) {
	var out, errb bytes.Buffer
	rc := dispatch(nil, failingReader{}, &out, &errb)
	if rc != 0 {
		t.Errorf("arg-less: rc=%d, want 0", rc)
	}
	if !strings.Contains(out.String(), "usage: shizo [command]") {
		t.Errorf("arg-less: output %q missing usage", out.String())
	}
	if strings.Contains(out.String(), "permissionDecision") {
		t.Errorf("arg-less leaked a hook decision: %q", out.String())
	}
}
