# OpenAI Codex

shizo runs as Codex's `PreToolUse` hook for the `Bash` tool.

## Install

Add this to `~/.codex/hooks.json` (or `$CODEX_HOME/hooks.json`) for all projects, to
`.codex/hooks.json` in a trusted project, or to `/etc/codex/hooks.json` for the whole
system:

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [{ "type": "command", "command": "shizo hook codex" }]
      }
    ]
  }
}
```

Use an absolute path if `shizo` isn't in the `PATH` Codex starts with. Then review and
trust the hook with `/hooks` in the CLI; Codex asks again whenever the command changes.

`shizo install agents-skill` adds the [agent skill](GETTING_STARTED.md#agent-skill).

Try the hook by hand, inside the sandbox:

```console
$ cd ~/app
$ echo '{"tool_name":"Bash","cwd":"/home/me/app","tool_input":{"command":"git commit -m x"}}' \
    | shizo hook codex
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no allow rule matched, and Codex has no ask — denied instead: no rule matches: git commit -m x"}}
```

## Decisions

Codex doesn't support a hook's `"ask"`: it marks the hook as failed and **runs the
command anyway**. An empty output runs it, too. shizo therefore denies instead, and the
reason lists every command that needed a confirmation.

| shizo | Codex receives | Effect |
| --- | --- | --- |
| allow | `allow` with the unchanged command as `updatedInput` | runs without a prompt; Codex rejects an `allow` without `updatedInput` |
| deny | `deny` with the reason | blocked; the reason is shown |
| `ask` rule, or no rule matches | `deny` with the reason | blocked |

This also applies under `returntype automode`.

shizo always exits with 0, because Codex reliably blocks only on a valid `deny` that has
a reason. It would run the command after most other exits. A Go panic still blocks,
since it exits with 2 and prints to stderr.

## Notes

- **Project directory.** The `.shizo` comes from the directory in which Codex runs the
  hook, which is where the session started. The `cwd` in the payload follows the
  `workdir` the agent picks per call, so it only serves relative paths and redirects.
  Don't put a `cd` in front of `shizo hook codex`; that would select another project's
  rules.
- **Crashes.** If the hook process is killed, for example because memory runs out, Codex
  runs the command.
- **Other tools** aren't checked. Limit them with the sandbox.
