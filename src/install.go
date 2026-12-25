package main

import (
	"fmt"
	"os"
	"path/filepath"
)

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

type installTarget struct {
	project, local, global string
	install                func(path string) (done string, err error)
}

func installTargets() map[string]installTarget {
	home := os.Getenv("HOME")
	skill := filepath.Join("skills", "shizo", "SKILL.md")
	return map[string]installTarget{
		"claude-hook": {filepath.Join(".claude", "settings.json"), filepath.Join(".claude", "settings.local.json"),
			filepath.Join(home, ".claude", "settings.json"), installClaudeHook},
		"pi-extension": {filepath.Join(".pi", "extensions", "shizo.ts"), "",
			filepath.Join(home, ".pi", "agent", "extensions", "shizo.ts"), extensionInstaller("pi extension", embeddedPiExtension)},
		"opencode-plugin": {filepath.Join(".opencode", "plugins", "shizo.js"), "",
			filepath.Join(opencodeConfigRoot(), "opencode", "plugins", "shizo.js"), extensionInstaller("opencode plugin", embeddedOpencodePlugin)},
		"claude-skill": {filepath.Join(".claude", skill), "", filepath.Join(home, ".claude", skill), installSkill},
		"agents-skill": {filepath.Join(".agents", skill), "", filepath.Join(home, ".agents", skill), installSkill},
	}
}

func runInstall(c *cli, args []string) int {
	scope := ""
	flags := map[string]flagFunc{}
	for _, name := range []string{"--project", "--local", "--global"} {
		flags[name] = func([]string) (int, error) {
			if scope != "" && scope != name {
				return 0, fmt.Errorf("%s and %s are mutually exclusive", scope, name)
			}
			scope = name
			return 0, nil
		}
	}
	names, rc, done := c.parse(args, argSpec{flags: flags, max: len(args), noun: "argument"})
	if done {
		return rc
	}
	const oneTarget = "expected exactly one target: claude-hook, pi-extension, opencode-plugin, claude-skill, or agents-skill"
	if len(names) != 1 {
		return c.misuse(oneTarget)
	}
	target, ok := installTargets()[names[0]]
	if !ok {
		return c.misuse(oneTarget)
	}
	path := target.project
	switch scope {
	case "--local":
		path = target.local
	case "--global":
		path = target.global
	}
	if path == "" {
		return c.misuse("%s has no --local scope", names[0])
	}
	result, err := target.install(path)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.stdout, "%s -> %s\n", result, path)
	return 0
}

const alreadyInstalled = "already installed"
