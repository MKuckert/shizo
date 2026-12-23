package main

import (
	"fmt"
	"io"
)

// Operator side of the CLI: overview, help and subcommand routing. The hook
// entrypoint is in main.go; nothing here takes part in a decision.

// version is the build version, stamped at build time via
// -ldflags "-X main.version=...". Defaults to "dev" for plain `go build`.
var version = "dev"

// rootUsage is the top-level overview printed by `help`/`--help`/`-h`/`-?`.
// It indexes the operator subcommands; each owns its own detailed usage const.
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

// runCommand routes operator subcommands. Arg-less prints usage and exits — it
// never reads stdin. An unrecognised first arg is a mistyped subcommand, not
// hook input, so it errors rather than blocking on stdin.
func runCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "--version", "-v":
			fmt.Fprintln(stdout, "shizo "+version)
			return 0
		case "help", "--help", "-h", "-?":
			return runHelp(args[1:], stdout)
		case "validate":
			return runValidate(args[1:], stdout, stderr)
		case "attest":
			return runAttest(args[1:], stdout, stderr)
		case "add":
			return runAdd(args[1:], stdout, stderr)
		case "edit":
			return runEdit(args[1:], stdout, stderr)
		case "test":
			return runTest(args[1:], stdin, stdout, stderr)
		case "selfcheck":
			return runSelfcheck(args[1:], stdout, stderr)
		case "install":
			return runInstall(args[1:], stdout, stderr)
		case "info":
			return runInfo(args[1:], stdout, stderr)
		case "docs":
			return runDocs(args[1:], stdout, stderr)
		default:
			fmt.Fprintf(stderr, "shizo: unknown command %q\n\n%s\n", args[0], rootUsage)
			return 2
		}
	}
	return runHelp(nil, stdout)
}

// runHelp prints the top-level overview, or a named command's own usage const.
// Unknown or empty command falls back to rootUsage. Always exit 0; never reads
// stdin or emits a hook decision.
func runHelp(args []string, stdout io.Writer) int {
	usage := rootUsage
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			usage = hookUsage
		case "validate":
			usage = validateUsage
		case "attest":
			usage = attestUsage
		case "add":
			usage = addUsage
		case "edit":
			usage = editUsage
		case "test":
			usage = testUsage
		case "selfcheck":
			usage = selfcheckUsage
		case "install":
			usage = installUsage
		case "info":
			usage = infoUsage
		case "docs":
			usage = docsUsage
		}
	}
	fmt.Fprintln(stdout, usage)
	return 0
}

// hookUsage documents the hook entrypoints invoked by shizo.sh (and, for the
// other events, directly by the harness). This is the only subcommand that
// reads stdin and logs decisions.
const hookUsage = `shizo hook <event> — the hook entrypoint.

usage: shizo hook <event>

Events:
  pretooluse  Claude Code (also spoken by the pi and opencode plugins via shizo.sh)
  codex       OpenAI Codex (registered in hooks.json, see docs/CODEX.md)
  copilot     GitHub Copilot CLI (registered in hooks/*.json, see docs/COPILOT.md)

The event reads its harness's hook JSON on stdin, evaluates the command
against the rule tiers, and emits that harness's decision envelope on stdout.
The only mode that logs (see $SHIZO_DIR/logs).`
