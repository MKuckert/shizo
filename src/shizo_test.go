package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func TestGate(t *testing.T) {
	answer := func(decision string) string {
		return `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"` + decision + `","permissionDecisionReason":"ok"}}`
	}
	const denied = `"permissionDecision":"deny"`
	for _, c := range []struct {
		name, stub string
		home       string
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
		gate := testenv.WriteFile(t, engine, "shizo.sh", string(embeddedWrapper))
		if c.stub != "" {
			testenv.WriteExe(t, engine, "shizo")
			testenv.WriteFile(t, engine, "shizo", "#!/bin/sh\n"+c.stub+"\n")
		}
		if c.home != "" {
			testenv.WriteFile(t, home, c.home, "x")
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

func TestWrapperFindsEngineAndCreatesLogDir(t *testing.T) {
	top := testenv.RealTempDir(t)
	engine := filepath.Join(top, "an engine*")
	testenv.WriteFile(t, engine, "shizo.sh", string(embeddedWrapper))
	testenv.WriteExe(t, engine, "shizo")
	testenv.WriteFile(t, engine, "shizo", "#!/bin/sh\nprintf '{%s}' \"$0\"\n")
	if err := os.Symlink(engine, filepath.Join(top, "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ cwd, script, want string }{
		{"/", engine + "/shizo.sh", engine},
		{engine, "shizo.sh", engine},
		{engine, "./shizo.sh", engine},
		{top, "an engine*/shizo.sh", engine},
		{top, "an engine*//shizo.sh", engine},
		{engine, "../an engine*/shizo.sh", engine},
		{top, "link/shizo.sh", top + "/link"},
	} {
		home := t.TempDir()
		cmd := exec.Command("/bin/sh", c.script)
		cmd.Dir = c.cwd
		cmd.Env = []string{"HOME=" + home, "PATH=/bin:/usr/bin", "CDPATH=/"}
		out, err := cmd.Output()
		if want := "{" + c.want + "/shizo}"; err != nil || string(out) != want {
			t.Errorf("%s in %s: %q, %v; want %q", c.script, c.cwd, out, err, want)
		}
		if !testenv.Exists(filepath.Join(home, ".shizo/logs/shizo.log")) {
			t.Errorf("%s in %s: no log directory created", c.script, c.cwd)
		}
	}
}

func BenchmarkWrapper(b *testing.B) {
	engine, home := b.TempDir(), b.TempDir()
	wrapper := testenv.WriteFile(b, engine, "shizo.sh", string(embeddedWrapper))
	testenv.WriteExe(b, engine, "shizo")
	testenv.WriteFile(b, engine, "shizo", "#!/bin/sh\nprintf '{}'\n")
	for b.Loop() {
		cmd := exec.Command("/bin/sh", wrapper)
		cmd.Env = []string{"HOME=" + home, "PATH=/bin:/usr/bin"}
		cmd.Stdin = strings.NewReader("{}")
		if out, err := cmd.Output(); err != nil || string(out) != "{}" {
			b.Fatalf("%q, %v", out, err)
		}
	}
}
