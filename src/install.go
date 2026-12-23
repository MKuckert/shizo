package main

import (
	"fmt"
	"io"
	"strings"
)

// The `install claude-hook` subcommand registers the shizo.sh wrapper as a
// PreToolUse/Bash hook in a Claude Code settings file (see
// docs/CLAUDE_CODE_HOOKS.md). Operator-only: it never touches the hook
// pipeline. It merges into whatever is already in the file and refuses to
// write over JSON it cannot parse. The pi-extension/opencode-plugin and
// claude-skill/agents-skill targets copy embedded assets with an idempotent,
// never-clobber render.

const installUsage = `shizo install — wire shizo into a coding agent. Operator-only;
never touches the hook pipeline.

usage: shizo install claude-hook [--project | --local | --global]
       shizo install pi-extension [--project | --global]
       shizo install opencode-plugin [--project | --global]
       shizo install claude-skill [--project | --global]
       shizo install agents-skill [--project | --global]

claude-hook registers the shizo.sh wrapper as a PreToolUse/Bash hook in a
Claude Code settings file, merging into whatever is already there; it writes
the wrapper next to the binary from the embedded source if missing.
pi-extension copies the embedded pi extension into pi's extension directory
with the materialized wrapper path written in (docs/PI.md), and creates
shizo.sh next to the binary if missing. The file ends in a checksum marker: an
untouched previous install (older source, stale wrapper path) is updated in
place, a hand-edited or foreign file is refused.
opencode-plugin copies the embedded OpenCode plugin into OpenCode's plugin
directory with the same idempotent render (docs/OPENCODE.md).
claude-skill writes the embedded shizo agent skill for Claude Code;
agents-skill writes it to the shared .agents/skills location read by Codex,
Copilot CLI, OpenCode, and pi (global: Codex and pi). The file ends in a
checksum marker: an untouched previous install is updated in place, a
hand-edited or foreign file is refused.

Flags:
  --project   claude-hook: .claude/settings.json in the cwd (default)
              pi-extension: .pi/extensions/shizo.ts in the cwd (default)
              opencode-plugin: .opencode/plugins/shizo.js in the cwd (default)
              claude-skill: .claude/skills/shizo/SKILL.md in the cwd (default)
              agents-skill: .agents/skills/shizo/SKILL.md in the cwd (default)
  --local     claude-hook only: .claude/settings.local.json in the cwd
  --global    claude-hook: $HOME/.claude/settings.json
              pi-extension: $HOME/.pi/agent/extensions/shizo.ts
              opencode-plugin: $HOME/.config/opencode/plugins/shizo.js
              claude-skill: $HOME/.claude/skills/shizo/SKILL.md
              agents-skill: $HOME/.agents/skills/shizo/SKILL.md

Exit 0 on success (or if already installed), 1 on an I/O or parse
problem, 2 on a usage problem.`

// installScope is where an install lands. Only runInstall reads the flags.
type installScope int

const (
	scopeProject installScope = iota // the default
	scopeLocal
	scopeGlobal
)

var installScopes = map[string]installScope{
	"--project": scopeProject, "--local": scopeLocal, "--global": scopeGlobal,
}

func runInstall(args []string, stdout, stderr io.Writer) int {
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "install: "+format+"\n\n%s\n", append(a, installUsage)...)
		return 2
	}

	targetFlag := ""
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help":
			fmt.Fprintln(stdout, installUsage)
			return 0
		case "--project", "--local", "--global":
			if targetFlag != "" && targetFlag != a {
				return usageErr("%s and %s are mutually exclusive", targetFlag, a)
			}
			targetFlag = a
		default:
			if strings.HasPrefix(a, "-") {
				return usageErr("unknown argument %q", a)
			}
			positional = append(positional, a)
		}
	}
	if len(positional) != 1 {
		return usageErr("expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill")
	}
	scope := installScopes[targetFlag]
	global := scope == scopeGlobal
	switch positional[0] {
	case "claude-hook":
		return installClaudeHook(scope, stdout, stderr)
	case "pi-extension", "opencode-plugin", "claude-skill", "agents-skill":
		if scope == scopeLocal {
			return usageErr("%s has no --local scope", positional[0])
		}
		switch positional[0] {
		case "pi-extension":
			return installPiExtension(global, stdout, stderr)
		case "opencode-plugin":
			return installOpencodePlugin(global, stdout, stderr)
		case "claude-skill":
			return installSkill(skillTarget(".claude", global), stdout, stderr)
		default:
			return installSkill(skillTarget(".agents", global), stdout, stderr)
		}
	default:
		return usageErr("expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill")
	}
}
