# Claude Code

shizo runs as Claude Code's `PreToolUse` hook for the `Bash` tool. This page is also the
reference for the hook format that the [pi](PI.md) and [OpenCode](OPENCODE.md) plugins
share.

## Install

```sh
shizo install claude-hook            # .claude/settings.json in this project
shizo install claude-hook --local    # .claude/settings.local.json
shizo install claude-hook --global   # ~/.claude/settings.json
```

This adds the following to the settings file and keeps what is already there:

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [{ "type": "command", "command": "/home/me/.shizo/engine/shizo.sh" }]
      }
    ]
  }
}
```

Always register `shizo.sh`, not the binary: the [wrapper](#wrapper) makes sure that a
crash denies. `shizo install claude-skill` adds the [agent
skill](GETTING_STARTED.md#agent-skill).

Try the hook by hand, inside the sandbox:

```console
$ echo '{"tool_name":"Bash","cwd":"/home/me/app","tool_input":{"command":"git push"}}' \
    | CLAUDE_PROJECT_DIR=/home/me/app ~/.shizo/engine/shizo.sh
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"denied by rule: deny git push ANY — pushing is left to the operator; commit locally and ask them to push"}}
```

### Auto mode

If you use Claude Code's auto mode, set `CLAUDE_CODE_THRIFTY_SONIC=0`. Otherwise its
system prompt tells the model to prefer `Bash` over `Read` and `Edit`, to save tokens.
The model then tends to edit files with `python3` and similar commands, which shizo
denies, and `/rewind` can't safely undo changes made through `Bash`.

## Input

The hook reads one JSON object from stdin:

| Field | Purpose |
| --- | --- |
| `tool_input.command` | the command to check |
| `cwd` | where it runs; base for relative paths and redirects |
| `project_dir` | project directory, sent only by the pi and OpenCode plugins |
| `session_id` | recorded in the log |
| `tool_name` | not checked, since the `Bash` matcher already selects the tool |

The [project directory](ARCHITECTURE.md#assumptions) selects the project tier. Without a
`project_dir`, it is `CLAUDE_PROJECT_DIR`, which Claude Code sets for its hooks and
which stays the same when `cwd` moves. The field wins, so that pi or OpenCode started
from a Claude Code session isn't judged by that session's project.

Malformed JSON, a missing or empty command, and a project directory that is missing,
empty, or relative deny. An unusable `project_dir` doesn't fall back to the variable.

### Outdated plugin copies

The pi extension and the OpenCode plugin are copies that an upgrade of shizo doesn't
touch. A copy that sends no `project_dir` is denied every command, and the reason names
the command to reinstall it. There is one exception: if pi or OpenCode was started from
inside a Claude Code session, the hook can't tell the difference and uses that session's
project rules. To avoid both, rerun `shizo install` after an upgrade and restart the
harness.

## Output

```json
{
  "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "allow|deny|ask",
    "permissionDecisionReason": "<reason>"
  }
}
```

The global [`returntype`](RULES.md#directives) directive decides what happens to
unmatched commands:

| Policy result | `decision` (default) | `automode` | Exit code |
| --- | --- | --- | --- |
| deny | deny | deny | 2 |
| allow | allow | allow | 0 |
| `ask` rule | ask | ask | 0 |
| unmatched | ask | nothing; Claude Code's classifier decides | 0 |
| unmatched, in a project with [`default deny`](RULES.md#unattended-projects) | deny | deny | 2 |

`allow` skips Claude Code's prompt, `ask` shows it, and `deny` blocks the command and
shows the reason to the agent. Claude Code blocks on exit code 2 even if it can't read
the JSON.

## Wrapper

Claude Code only blocks on exit code 2 or a valid deny. Other failures would let the
command through, so `shizo.sh` accepts exactly three results of `shizo hook pretooluse`:

| Result | Wrapper |
| --- | --- |
| exit 0 with JSON | passes it on |
| exit 0 with the word `defer` | prints nothing, so Claude Code decides |
| exit 2 with JSON | passes it on and exits 2 |
| anything else | prints a deny and exits 2 |

If `~/.shizo/logs` isn't writable, it denies without asking shizo. Error output goes to
`logs/shizo.log`.

The wrapper can't stop Claude Code from dropping a hook that takes too long. The command
then falls under Claude Code's own permissions; see [residual
risks](ARCHITECTURE.md#residual-risks).
