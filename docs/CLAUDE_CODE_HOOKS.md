# Claude Code hook protocol

`shizo` implements Claude Code's `PreToolUse` contract for the `Bash`
matcher. Register the installed `shizo.sh` wrapper rather than invoking the
binary directly — `shizo install claude-hook` does this for you, merging the
entry into an existing settings file; the README contains the resulting
settings shape. Claude Code reads agent skills only from `.claude/skills` and
`~/.claude/skills`, so the companion setup and troubleshooting skill comes
from `shizo install claude-skill [--global]` rather than `agents-skill`.

## Input

The hook reads one JSON object from stdin:

| Field | Purpose |
| --- | --- |
| `tool_input.command` | raw Bash source to evaluate |
| `cwd` | base for relative commands and redirect containment; recorded in the decision log |
| `project_dir` | project directory, sent by the pi and OpenCode plugins, which share this event; Claude Code does not send it |
| `session_id` | decision-log correlation |
| `tool_name` | sanity check after matcher selection |

The [project directory](ARCHITECTURE.md#assumptions) selects the project tier.
Without a `project_dir` field, it is the `CLAUDE_PROJECT_DIR` environment
variable, which Claude Code sets for its hooks and keeps at the session's project
when `cwd` moves. The field wins so that a plugin host started from a Claude Code
session is not judged by that session's project.

Malformed JSON and a missing or empty command deny. So does a project directory
that is missing, empty, or relative; a `project_dir` that is present but unusable
does not fall through to the environment variable. The policy then follows
[`EVALUATION.md`](EVALUATION.md).

### Outdated plugin copies

The installed pi extension and OpenCode plugin are copies that upgrading shizo does
not update. One that sends no `project_dir` is denied every command, with a reason
naming the reinstall command. The exception is a pi or OpenCode started from inside
a Claude Code session: the hook cannot tell such a call from Claude Code's own, so
it uses the inherited `CLAUDE_PROJECT_DIR`, and that session's project rules apply.
Re-running `shizo install` after an upgrade and restarting the harness avoids both.

## Output modes

The global [`returntype` directive](RULES.md#directives) controls output.

In `decision` mode (the default), every result is emitted as:

```json
{
  "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "allow|deny|ask",
    "permissionDecisionReason": "<specific reason>"
  }
}
```

`allow` bypasses Claude Code's prompt, `ask` invokes it, and `deny` blocks with
a reason. In `automode`, explicit allows and denials are still emitted, but an
unmatched `ask` defers to Claude Code's classifier:

| Policy result | `decision` | `automode` |
| --- | --- | --- |
| deny | deny object | deny object |
| allow | allow object | allow object |
| unmatched | ask object | no decision |

The binary represents a deliberate defer as the literal `defer`; `shizo.sh`
converts it to empty stdout. This distinguishes defer from a crash inside the
wrapper.

## Exit status

Claude Code blocks `PreToolUse` only on exit 2. Other failures, empty output,
and invalid output can fail open, so `shizo` uses this contract:

| Result | stdout | Exit |
| --- | --- | --- |
| deny | deny JSON | 2 |
| allow or ask | decision JSON | 0 |
| defer | `defer` | 0 |

Exit 2 remains blocking even if Claude Code cannot parse the JSON body.

## Wrapper

`shizo.sh` reads stdin once, checks that `$HOME/.shizo/logs` is writable,
runs `shizo hook pretooluse`, and accepts only these combinations:

- exit 0 plus decision JSON: forward the JSON
- exit 0 plus `defer`: emit nothing
- exit 2 plus deny JSON: forward it and exit 2
- anything else: emit a synthetic deny and exit 2

Stderr goes to `logs/shizo.log` for diagnosis. If logging is unavailable, the
wrapper emits an actionable deny without running the policy. `SHIZO_DEBUG`
additionally copies raw input to `logs/stdin.log`; it must remain disabled in
normal use because command arguments may contain secrets.

The wrapper cannot intercept a Claude Code hook timeout, which therefore still
fails open. Logs are writable by the sandboxed process and are not audit-grade.
See [`ARCHITECTURE.md`](ARCHITECTURE.md#residual-risks).
