package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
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

func runTest(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, testUsage)
		return 0
	}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, testUsage) }
	cwd := fs.String("cwd", "", "working directory for resolution")
	projectDir := fs.String("project-dir", "", "session's project directory")
	assumeSandboxed := fs.Bool("assume-sandboxed", false, "treat the process as sandboxed")
	asJSON := fs.Bool("json", false, "emit the machine-readable log-line shape")
	stdinJSON := fs.Bool("stdin-json", false, "read a full hook JSON from stdin")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	command := strings.Join(fs.Args(), " ")
	var sent optString

	if *stdinJSON {
		raw, _ := io.ReadAll(stdin)
		in, reason := copilotHarness{}.Parse(raw)
		if reason != "" {
			fmt.Fprintf(stderr, "test: %s\n", reason)
			return 2
		}
		command = in.ToolInput.Command
		if *cwd == "" {
			*cwd = in.Cwd
		}
		sent = in.ProjectDir
	} else if command == "" {
		raw, _ := io.ReadAll(stdin)
		command = strings.TrimSpace(string(raw))
	}

	if strings.TrimSpace(command) == "" {
		fmt.Fprintf(stderr, "test: no command given\n\n%s\n", testUsage)
		return 2
	}

	if *cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			*cwd = wd
		}
	}
	if abs, err := filepath.Abs(*cwd); err == nil {
		*cwd = abs
	}
	flagSet := false
	fs.Visit(func(f *flag.Flag) { flagSet = flagSet || f.Name == "project-dir" })
	switch {
	case flagSet:
		if abs, err := filepath.Abs(*projectDir); err == nil && *projectDir != "" {
			*projectDir = abs
		}
	case sent.set:
		*projectDir = sent.value
	default:
		*projectDir = *cwd
	}

	cfg := loadPolicy(operatorRoot(), *projectDir)

	env := currentEnviron()
	if *assumeSandboxed {
		env.sandboxed = true
	}

	outcome, logs := decide(command, *cwd, cfg, env)

	if *asJSON {
		evaluated := hookInput{Cwd: *cwd}
		evaluated.ToolInput.Command = command
		b, _ := json.MarshalIndent(newLogLine(evaluated, *projectDir, outcome, logs, cfg.ignoredTexts()), "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else {
		renderTest(stdout, outcome, logs)
	}

	if outcome.Kind == kindDeny && !env.sandboxed && strings.HasPrefix(outcome.Reason, "sandbox gate:") {
		fmt.Fprintln(stderr, "hint: this deny is the sandbox gate; re-run with --assume-sandboxed to acknowledge this reason")
		if !*asJSON {
			fmt.Fprintln(stderr, "      rule matches are evaluated now even if no sandbox is open")
			env.sandboxed = true
			ruled, ruledLogs := decide(command, *cwd, cfg, env)
			fmt.Fprintln(stdout)
			renderTest(stdout, ruled, ruledLogs)
		}
	}

	if outcome.Kind == kindDeny {
		return 2
	}
	return 0
}

func renderTest(w io.Writer, outcome Outcome, logs []cmdLog) {
	col := newColorer(w)
	fmt.Fprintf(w, "decision: %s\n", colorDecision(col, outcome.Kind.String()))
	fmt.Fprintf(w, "reason:   %s\n", outcome.Reason)
	if len(logs) == 0 {
		return
	}
	fmt.Fprintln(w, "commands:")
	for _, cl := range logs {
		padded := fmt.Sprintf("%-5s", cl.Decision)
		line := "  " + colorDecision(col, padded) + " " + strings.Join(cl.Argv, " ")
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
