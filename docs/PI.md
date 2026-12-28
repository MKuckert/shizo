# pi

shizo runs as a pi extension that checks every `bash` call through the same
[wrapper](CLAUDE_CODE_HOOKS.md#wrapper) as Claude Code.

## Install

```sh
shizo install pi-extension             # .pi/extensions/shizo.ts in this project
shizo install pi-extension --global    # ~/.pi/agent/extensions/shizo.ts
```

Then start pi inside the [sandbox](SANDBOX.md). `shizo install agents-skill [--global]`
adds the [agent skill](GETTING_STARTED.md#agent-skill).

The extension calls the `shizo.sh` next to the binary, which `shizo info --hook-command`
prints. Set `SHIZO_HOOK` to an absolute path to use another one.

## Decisions

| shizo | pi |
| --- | --- |
| allow | runs the command |
| ask | asks you, with the reason above the command and, if a segment is unmatched, a [`shizo add`](CLI.md#add) line that builds a rule for it; without a UI, the command is blocked |
| no answer under `automode` | the same as ask |
| deny | blocks the command; the model receives the reason |

Paste the `shizo add` line into a shell in the project directory, outside the sandbox.
Since the agent wrote the command, the line contains it only if single quotes make it
safe to paste. Otherwise, for example if it contains a single quote or a line break, the
line says `<command>` instead.

A command can imitate this line. In the dialog, every line of the command and every
further line of the reason therefore starts with `│`, and control and invisible characters
are escaped. Never paste a line that starts with `│`.

If the wrapper can't start, crashes, or prints something unreadable, the command is
blocked.

## Upgrade

The extension is a copy that upgrading shizo doesn't touch. Rerun
`shizo install pi-extension` (with `--global` for a global install) and restart pi. An
[outdated copy](CLAUDE_CODE_HOOKS.md#outdated-plugin-copies) may be denied every command
or be judged by the wrong project's rules.

To remind you, the extension compares itself with the installed binary when a session
starts, and shows a warning with the command to run if they differ. `/reload` doesn't
check again. The comparison never affects a decision, and it stays silent if it can't
tell, for example without a UI or if `SHIZO_HOOK` isn't an absolute path.

`shizo install` updates an untouched copy in place. It refuses a file that you edited or
that comes from elsewhere; remove that first.

## Notes

- **Project directory.** pi runs every command in the session directory, which also
  selects the `.shizo`.
- **Other tools** such as `read`, `write`, and `edit` aren't checked. Limit them with
  the sandbox.
