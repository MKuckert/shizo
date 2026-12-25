# GitHub Copilot CLI

shizo runs as Copilot CLI's `preToolUse` hook.

## Install

Save this as `.github/hooks/shizo.json` in the project, or as
`~/.copilot/hooks/shizo.json` (or below `$COPILOT_HOME/hooks/`) for all projects:

```json
{
  "version": 1,
  "hooks": {
    "preToolUse": [
      { "type": "command", "bash": "shizo hook copilot" }
    ]
  }
}
```

Use an absolute path if `shizo` isn't in the `PATH` Copilot starts with. The fields
`exec`/`args` and the cross-platform `command` work as well.

`shizo install agents-skill` adds the [agent skill](GETTING_STARTED.md#agent-skill) to
the project. For all projects, copy the file to `~/.copilot/skills/shizo/`.

Try the hook by hand, inside the sandbox:

```console
$ echo '{"toolName":"bash","toolArgs":"{\"command\":\"git commit -m x\"}","cwd":"/home/me/app"}' \
    | shizo hook copilot
{"permissionDecision":"deny","permissionDecisionReason":"no allow rule matched, and Copilot auto-approves ask (github/copilot-cli#3590) — denied instead: no rule matches: git commit -m x"}
```

## Decisions

Since version 1.0.53, Copilot approves a hook's `"ask"` by itself: the dialog appears
for a moment and closes without your input (github/copilot-cli#3590). shizo therefore
denies instead, and the reason lists every command that needed a confirmation.

| shizo | `decision` (default) | `automode` |
| --- | --- | --- |
| allow | `allow` | `allow` |
| deny | `deny` with the reason, exit 2 | the same |
| `ask` rule | `deny` with the reason, exit 2 | the same |
| no rule matches | `deny` with the reason, exit 2 | no output; Copilot's own permissions decide |
| no rule matches, under a project's `default deny` | `deny` with the reason, exit 2 | the same |
| other tool than `bash` | no output; Copilot's own permissions decide | the same |

Copilot also blocks when the hook crashes or exits with another code.

## Notes

- **Project directory.** Copilot starts every command in the session directory, so the
  payload's `cwd` also selects the `.shizo`. A payload without an absolute `cwd` denies.
- **Payload.** Both formats work: `toolName`/`toolArgs`, and `tool_name`/`tool_input` as
  used by VS Code and plugins in Claude's format.
- **Timeout.** After 30 seconds by default, Copilot drops the hook and falls back to its
  own permissions.
- **Other tools** such as `view` and `edit` aren't checked. Limit them with the sandbox.
