package main

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

const testUsage = `usage: shizo test [flags] [COMMAND]

Dry-run COMMAND through the gate pipeline and print the decision. COMMAND may be
given as arguments, or read from stdin when omitted. Exit codes mirror the hook:
2 on deny, 0 on allow/ask.

Flags:
  --cwd DIR           working directory for relative paths and redirects
                      (default: current dir)
  --project-dir DIR   session's project directory, whose .shizo is the project
                      tier (default: the --cwd directory)
  --assume-sandboxed  treat the process as sandboxed (skip the sandbox gate)
  --json              emit the machine-readable log-line shape instead of a table
  --stdin-json        read a full hook JSON from stdin (Claude/Codex or Copilot
                      format; command, cwd, and project_dir from it)`

func runTest(c *cli, args []string) int {
	fs := c.flagSet()
	cwd := fs.String("cwd", "", "working directory for resolution")
	projectDir := fs.String("project-dir", "", "session's project directory")
	assumeSandboxed := fs.Bool("assume-sandboxed", false, "treat the process as sandboxed")
	asJSON := fs.Bool("json", false, "emit the machine-readable log-line shape")
	stdinJSON := fs.Bool("stdin-json", false, "read a full hook JSON from stdin")
	if fs.Parse(args) != nil {
		return 2
	}

	var in hookInput
	in.ToolInput.Command = strings.Join(fs.Args(), " ")
	if *stdinJSON {
		raw, _ := io.ReadAll(c.stdin)
		var err error
		if in, err = (copilotHarness{}).Parse(raw); err != nil {
			c.fail(err)
			return 2
		}
	} else if in.ToolInput.Command == "" {
		raw, _ := io.ReadAll(c.stdin)
		in.ToolInput.Command = strings.TrimSpace(string(raw))
	}
	if in.requireCommand() != nil {
		return c.misuse("no command given")
	}

	in.Cwd = absolute(orWorkingDir(cmp.Or(*cwd, in.Cwd)))
	if !in.ProjectDir.set {
		in.ProjectDir.value = in.Cwd
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "project-dir" {
			in.ProjectDir.value = absolute(*projectDir)
		}
	})
	return c.dryRun(in, *assumeSandboxed, *asJSON)
}

func (c *cli) dryRun(in hookInput, assumeSandboxed, asJSON bool) int {
	cfg := loadPolicy(operatorRoot(), in.ProjectDir.value)
	env := currentEnviron()
	env.sandboxed = env.sandboxed || assumeSandboxed
	outcome, logs := decide(in.ToolInput.Command, in.Cwd, cfg, env)

	if asJSON {
		in.SessionID = "" // the run is not part of the session
		b, _ := json.MarshalIndent(newLogLine(in, in.ProjectDir.value, outcome, logs, cfg.ignoredTexts()), "", "  ")
		fmt.Fprintln(c.stdout, string(b))
	} else {
		renderTest(c.stdout, outcome, logs)
	}
	if outcome.Kind != kindDeny {
		return 0
	}
	if strings.HasPrefix(outcome.Reason, "sandbox gate:") {
		fmt.Fprintln(c.stderr, "hint: this deny is the sandbox gate; re-run with --assume-sandboxed to acknowledge this reason")
		if !asJSON {
			fmt.Fprintln(c.stderr, "      rule matches are evaluated now even if no sandbox is open")
			env.sandboxed = true
			outcome, logs = decide(in.ToolInput.Command, in.Cwd, cfg, env)
			fmt.Fprintln(c.stdout)
			renderTest(c.stdout, outcome, logs)
		}
	}
	return 2
}

// absolute keeps an empty path, which loadPolicy denies.
func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil && path != "" {
		return abs
	}
	return path
}

func renderTest(w io.Writer, outcome Outcome, logs []cmdLog) {
	col := newColorer(w)
	fmt.Fprintf(w, "decision: %s\nreason:   %s\n", colorDecision(col, outcome.Kind.String()), outcome.Reason)
	if len(logs) > 0 {
		fmt.Fprintln(w, "commands:")
	}
	for _, cl := range logs {
		line := "  " + colorDecision(col, fmt.Sprintf("%-5s", cl.Decision)) + " " + strings.Join(cl.Argv, " ")
		if cl.Resolved != "" {
			line += "  (" + cl.Resolved + ")"
		}
		if cl.Rule != "" {
			line += "  [" + cl.Rule + "]"
		}
		fmt.Fprintln(w, line)
	}
}

func colorDecision(col colorer, s string) string {
	switch strings.TrimSpace(s) {
	case "deny":
		return col.error(s)
	case "allow":
		return col.success(s)
	default:
		return col.warning(s)
	}
}
