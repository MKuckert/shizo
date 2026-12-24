package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

var version = "dev"

const rootUsage = `shizo — a fail-closed gate for agentic harnesses' shell tools
that allowlists Bash commands at subcommand granularity. "hook <event>" is the
hook entrypoint: it reads the harness's hook JSON on stdin and emits a
decision. Every other subcommand is operator-only and never touches the hook
pipeline; with no arguments this prints usage and exits (it never reads stdin).

usage: shizo [command] [args]

Commands:
  hook <event> hook mode: read the harness's hook JSON on stdin, emit a decision
  validate    lint rule files (all errors + semantic warnings)
  attest      record operator approval of a rule tier (required before it is trusted)
  add         build a project rule from a command with a short menu, then attest it
  edit        change a rule tier in $EDITOR or merge a draft into it, then attest it
  test        dry-run a command through the evaluation pipeline
  selfcheck   verify the sandbox enforces the install's read/write shape
  install     register the Claude Code hook, pi extension, or opencode plugin,
              or write the shizo agent skill
  info        print the paths shizo resolves (rules, logs, engine, hook command)
  docs        view the embedded operator docs (list with no argument)
  help [cmd]  show this overview, or detailed usage for a command
              (aliases: --help, -h, -?)
  --version   print the version (alias: -v)
  (none)      → help

Rules live in $SHIZO_DIR (default ~/.shizo): the global
tier under global/rules, an optional per-project tier at <project dir>/.shizo.
See docs/RULES.md. Run "shizo help <command>" for per-command usage.`

var commands = map[string]struct {
	usage string
	run   func(c *cli, args []string) int
}{
	"hook":      {usage: hookUsage},
	"validate":  {validateUsage, runValidate},
	"attest":    {attestUsage, runAttest},
	"add":       {addUsage, runAdd},
	"edit":      {editUsage, runEdit},
	"test":      {testUsage, runTest},
	"selfcheck": {selfcheckUsage, runSelfcheck},
	"install":   {installUsage, runInstall},
	"info":      {infoUsage, runInfo},
	"docs":      {docsUsage, runDocs},
}

func runCommand(args []string, c cli) int {
	if len(args) == 0 {
		args = []string{"help"}
	}
	c.name, args = args[0], args[1:]
	switch c.name {
	case "--version", "-v":
		fmt.Fprintln(c.stdout, "shizo "+version)
		return 0
	case "help", "--help", "-h", "-?":
		usage := rootUsage
		if len(args) > 0 && commands[args[0]].usage != "" {
			usage = commands[args[0]].usage
		}
		fmt.Fprintln(c.stdout, usage)
		return 0
	}
	cmd := commands[c.name]
	if cmd.run == nil {
		fmt.Fprintf(c.stderr, "shizo: unknown command %q\n\n%s\n", c.name, rootUsage)
		return 2
	}
	c.usage = cmd.usage
	if len(args) > 0 && isHelp(args[0]) {
		fmt.Fprintln(c.stdout, c.usage)
		return 0
	}
	return cmd.run(&c, args)
}

// A cli is one run of an operator command.
type cli struct {
	name, usage    string
	stdin          io.Reader
	stdout, stderr io.Writer
}

func (c *cli) misuse(format string, a ...any) int {
	fmt.Fprintf(c.stderr, "%s: %s\n\n%s\n", c.name, fmt.Sprintf(format, a...), c.usage)
	return 2
}

func (c *cli) fail(err error) int {
	fmt.Fprintf(c.stderr, "%s: %s\n", c.name, err)
	return 1
}

var errInSandbox = errors.New("this command must be run outside the sandbox")

// A flagFunc handles its flag and returns how many of the arguments after it it took.
type flagFunc func(rest []string) (int, error)

func on(b *bool) flagFunc {
	return func([]string) (int, error) { *b = true; return 0, nil }
}

// argSpec describes a command line. noun is what an error calls an unknown flag.
type argSpec struct {
	flags map[string]flagFunc
	max   int
	noun  string
}

// parse returns the arguments that are no flags. With done, the command ends with rc.
func (c *cli) parse(args []string, spec argSpec) (rest []string, rc int, done bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		take, known := spec.flags[a]
		switch {
		case isHelp(a):
			fmt.Fprintln(c.stdout, c.usage)
			return nil, 0, true
		case known:
			used, err := take(args[i+1:])
			if err != nil {
				return nil, c.misuse("%s", err), true
			}
			i += used
		case strings.HasPrefix(a, "-"), spec.max == 0 && spec.noun != "":
			return nil, c.misuse("unknown %s %q", cmp.Or(spec.noun, "flag"), a), true
		case len(rest) == spec.max:
			return nil, c.misuse("too many arguments"), true
		default:
			rest = append(rest, a)
		}
	}
	return rest, 0, false
}

func isHelp(arg string) bool { return arg == "-h" || arg == "--help" }

// flagSet is for the commands that take Go's flag syntax, such as -cwd=DIR.
func (c *cli) flagSet() *flag.FlagSet {
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	fs.Usage = func() { fmt.Fprintln(c.stderr, c.usage) }
	return fs
}

const hookUsage = `shizo hook <event> — the hook entrypoint.

usage: shizo hook <event>

Events:
  pretooluse  Claude Code (also spoken by the pi and opencode plugins via shizo.sh)
  codex       OpenAI Codex (registered in hooks.json, see docs/CODEX.md)
  copilot     GitHub Copilot CLI (registered in hooks/*.json, see docs/COPILOT.md)

The event reads its harness's hook JSON on stdin, evaluates the command
against the rule tiers, and emits that harness's decision envelope on stdout.
The only mode that logs (see $SHIZO_DIR/logs).`
