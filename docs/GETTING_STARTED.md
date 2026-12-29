# Getting started

Run these steps in a terminal outside the sandbox. shizo runs on Linux and macOS. The
`shizo` [agent skill](#7-tell-the-agent) can guide you through them.

## 1. Install

```sh
brew install mkuckert/tap/shizo   # prints the remaining setup steps
```

From source, with Go 1.27:

```sh
make install                      # into ~/.shizo; keeps existing rules
make install PREFIX=/tmp/x        # elsewhere, to try it out
```

A source install puts the binary into `~/.shizo/engine`; add that directory to your
`PATH`. Rules, approvals, and logs live below `~/.shizo` either way. `shizo info` prints
all paths.

## 2. Create the global rules

The global rules are required: without them, every command is denied. `make install`
creates and approves a starter file. If `shizo validate` reports it as missing, copy
[`conf/global-rules.starter`](../conf/global-rules.starter), which is also in the
release archive:

```sh
mkdir -p ~/.shizo/global ~/.shizo/logs
cp conf/global-rules.starter ~/.shizo/global/rules
```

Then review the file. It must trust the directories your tools are in, for example
`/opt/homebrew/bin`:

```sh
shizo edit --global   # opens $EDITOR, then records your approval
shizo validate        # reports errors and suspicious rules
```

## 3. Register the harness

Run this in the project directory, or add `--global` to cover all projects:

| Harness | Command |
| --- | --- |
| Claude Code | `shizo install claude-hook` |
| pi | `shizo install pi-extension` |
| OpenCode | `shizo install opencode-plugin` |
| Codex, Copilot CLI | add the JSON from [CODEX.md](CODEX.md) or [COPILOT.md](COPILOT.md) |

Restart the harness afterwards.

## 4. Set up the sandbox

The starter rules contain `sandbox nono`, so commands only run inside
[`nono`](https://nono.sh/). [SANDBOX.md](SANDBOX.md) has a profile to start from.

`sandbox dangerously-none` in the global rules removes this requirement and the approval
check with it. An agent could then change its own rules, so use it only where that
doesn't matter.

## 5. Verify

Dry-run three commands outside the sandbox. `--assume-sandboxed` skips only the check
for the sandbox:

```sh
shizo test --assume-sandboxed 'git status'    # allow
shizo test --assume-sandboxed 'git commit'    # ask
shizo test --assume-sandboxed 'git push'      # deny
```

Then run `shizo selfcheck` inside the sandbox. It ends with `selfcheck: PASS` if the
agent can't change shizo's own files.

Finally, let the agent run `eval true`. It has to be blocked with
`command 'eval' is unconditionally denied`. This proves that the harness really calls
shizo.

## 6. Add rules as you go

Start with few rules. When a prompt keeps coming back, turn it into a project rule:

```sh
shizo add "go test ./..."
```

The menu asks what to allow and how broadly, shows the result before and after, and
writes and approves the rule once you type `y`. To write several rules at once, use
`shizo edit`. [RULES.md](RULES.md#recipes) has recipes.

If the agent works while nobody watches, a prompt stops it until you return. Put
[`default deny`](RULES.md#unattended-projects) into the project's `.shizo` to deny such
commands instead.

## 7. Tell the agent

### Agent instructions

An agent that knows what shizo denies writes passing commands on the first try. Add this
to the project's `AGENTS.md` or `CLAUDE.md`:

```markdown
shizo checks every Bash call. Write plain, literal commands: no variables,
`$((…))`, `{a,b}`, assignments (`FOO=1 cmd`, `export`), `for` loops, functions,
heredocs, `eval`, `xargs`, `env`, or `sudo`. Instead, spell out values, make one
call per item, read and edit files with your file tools, and commit with
`git commit -m "title" -m "body"` or `-F <file>`. Call programs by name or
absolute path, and redirect output only into the project or `/tmp`, never
together with `cd`. If a call is denied, follow the reason and rewrite it; don't
try to get around it.
```

It saves round trips and enforces nothing; the rules do that.

### Agent skill

The `shizo` skill helps an agent with setup, rules, denials, reviewing the logs, and
promoting project rules to the global tier:

| Harness | This project | All projects |
| --- | --- | --- |
| Claude Code | `shizo install claude-skill` | `shizo install claude-skill --global` |
| Codex, pi | `shizo install agents-skill` | `shizo install agents-skill --global` |
| Copilot CLI | `shizo install agents-skill` | copy `SKILL.md` to `~/.copilot/skills/shizo/` |
| OpenCode | `shizo install agents-skill` | copy `SKILL.md` to `~/.config/opencode/skills/shizo/` |

Install only one of the two in a project whose harness reads both directories.
`npx skills add MKuckert/shizo --skill shizo` works too, but follows the main branch
instead of your installed release.

## Upgrade

`brew upgrade` or `make install` updates the binary and keeps your rules. The pi
extension, the OpenCode plugin, and the skill are copies: rerun their `shizo install`
command and restart the harness. An [outdated
copy](CLAUDE_CODE_HOOKS.md#outdated-plugin-copies) may be denied every command or be
judged by the wrong project's rules.

## Turn it off

Remove the registration from step 3, outside the sandbox. For Claude Code, that is the
`PreToolUse` entry in the settings file. Commands then run under the harness's own
permissions again.
