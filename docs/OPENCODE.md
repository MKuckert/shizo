# OpenCode

shizo runs as an OpenCode plugin that checks every shell call through the same
[wrapper](CLAUDE_CODE_HOOKS.md#wrapper) as Claude Code. The same file works with
OpenCode 1.x and 2.x.

## Install

```sh
shizo install opencode-plugin             # .opencode/plugins/shizo.js in this project
shizo install opencode-plugin --global    # ~/.config/opencode/plugins/shizo.js
```

The global path follows `$XDG_CONFIG_HOME` if it is set. Then start OpenCode inside the
[sandbox](SANDBOX.md).

`shizo install agents-skill` adds the [agent skill](GETTING_STARTED.md#agent-skill) to
the project. For all projects, copy the file to `~/.config/opencode/skills/shizo/`.

The plugin calls the `shizo.sh` next to the binary, which `shizo info --hook-command`
prints. Set `SHIZO_HOOK` to an absolute path to use another one.

## Decisions

| shizo | OpenCode |
| --- | --- |
| allow | runs the command, subject to OpenCode's own permissions |
| ask | blocks the command; the model receives the reason |
| no answer under `automode` | OpenCode's own permissions decide |
| deny | blocks the command; the model receives the reason |

The plugin has no prompt of its own, and OpenCode allows most things by default. If
shizo passed an ask on, the command would usually run unconfirmed, so the plugin blocks
it. For the same reason, an unmatched command under `automode` runs without a prompt on
a standard installation.

For a prompt, set the permission of the shell tool to `ask` in your OpenCode
configuration. It then covers the commands that shizo lets through; an ask from shizo
stays blocked.

If the wrapper can't start, crashes, or prints something unreadable, the command is
blocked.

## Upgrade

The plugin is a copy that upgrading shizo doesn't touch. Rerun
`shizo install opencode-plugin` (with `--global` for a global install) and restart
OpenCode. An [outdated copy](CLAUDE_CODE_HOOKS.md#outdated-plugin-copies) may be denied
every command or be judged by the wrong project's rules.

To remind you, the plugin compares itself with the installed binary after the first
shell call of a session, and of each subagent, and warns if they differ. In 1.x the
warning is a notification in the terminal UI, and a run without a UI shows none. In 2.x
it is a message in the session that the model sees as well. The comparison never affects
a decision, and it stays silent if it can't tell.

`shizo install` updates an untouched copy in place. It refuses a file that you edited or
that comes from elsewhere; remove that first.

## Notes

- **Project directory.** The session directory selects the `.shizo`. The `workdir` of a
  call only changes the base for relative paths and redirects.
- **Loading errors.** If OpenCode can't load the plugin, for example after a change to
  its API, commands are no longer checked. After an OpenCode upgrade, let the agent run
  `eval true`; it must be blocked.
- **Other tools** such as `read`, `write`, and `edit` aren't checked. Limit them with
  the sandbox. The shell tool is called `bash` in 1.x and `shell` in 2.x.
