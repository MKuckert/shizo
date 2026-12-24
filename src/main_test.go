package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispatchHook(t *testing.T) {
	f := newHook(t, "allow git status ANY\n", "")
	for _, event := range []string{"pretooluse", "codex", "copilot"} {
		var out bytes.Buffer
		stdin := strings.NewReader(hookPayload(t, "git status", "/tmp", ""))
		rc := dispatch([]string{"hook", event}, stdin, &out, &out)
		if got := parseAnswer(t, rc, out.String()); got.rc != 0 || got.decision != "allow" {
			t.Errorf("%s: %+v", event, got)
		}
	}
	f.run(2, "", "supported event", "hook")
	f.run(2, "", "supported event", "hook", "bogus")
	if f.out != "" {
		t.Errorf("bad event leaked stdout: %q", f.out)
	}
}

func TestPasswdHookRoot(t *testing.T) {
	if root := passwdHookRoot(); !filepath.IsAbs(root) || !strings.HasSuffix(root, "/.shizo") {
		t.Errorf("passwdHookRoot = %q, want an absolute path to .shizo", root)
	}
}

func TestRootDeniedUnderNono(t *testing.T) {
	for _, c := range []struct {
		euid int
		mode string
		deny bool
	}{{0, "nono", true}, {0, "dangerously-none", false}, {1000, "nono", false}} {
		if err := rootBlocksNono(c.euid, c.mode); (err != nil) != c.deny {
			t.Errorf("euid %d under %s: %v, want a deny: %v", c.euid, c.mode, err, c.deny)
		}
	}
}

func TestRunDeniesChangeablePathEntry(t *testing.T) {
	needs(t, os.Geteuid() != 0, "sandbox nono denies everything as root")
	f := newHook(t, "allow git status ANY\nallow cp ANY\nallow mkdir ANY\n", "")
	f.exe("cp", "mkdir")
	bin := f.bin
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ path, want string }{
		{ws + "/bin:" + bin, "deny"},
		{ws + "/missing:" + bin, "deny"},
		{bin + ":" + ws + "/bin", "allow"},
	} {
		t.Setenv("PATH", tc.path)
		for _, cmd := range []string{
			"git status",
			"cp payload bin/git && git status",
			"mkdir bin && cp payload bin/git && git status",
			"cp payload bin/git | git status",
		} {
			if got := f.hook(claudeHarness{}, hookPayload(t, cmd, ws, "")); got.decision != tc.want ||
				got.decision == "deny" && !strings.Contains(got.reason, "can be changed inside the sandbox") {
				t.Errorf("%q with PATH=%q: got %s, want %s", cmd, tc.path, got.raw, tc.want)
			}
		}
	}
}

func TestCurrentEnvironProbesOnlyInSandbox(t *testing.T) {
	for capFile, want := range map[string]bool{"": false, "/tmp/fake-cap": true} {
		t.Setenv("NONO_CAP_FILE", capFile)
		if got := currentEnviron().probe != nil; got != want {
			t.Errorf("NONO_CAP_FILE=%q: probe set = %v, want %v", capFile, got, want)
		}
	}
}
