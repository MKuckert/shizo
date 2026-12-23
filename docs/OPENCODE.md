# OpenCode integration

[`src/opencode-shizo.js`](../src/opencode-shizo.js) is an OpenCode plugin that
routes every shell tool call through the same `shizo.sh` wrapper Claude Code
uses (see [`CLAUDE_CODE_HOOKS.md`](CLAUDE_CODE_HOOKS.md)). It subscribes to
OpenCode's before-execution tool hook — `tool.execute.before` in 1.x,
`execute.before` in 2.x — so the policy pipeline in
[`EVALUATION.md`](EVALUATION.md) is unchanged.

One file serves both plugin generations: 2.x loads the default export's
`setup()` and registers a tool hook, 1.x loads the default export's `server()`
and receives a hook table. Both block by throwing from the before-hook, which
fails that one call and hands the error to the model.

## Install

`shizo install opencode-plugin` copies the plugin embedded in the binary into
OpenCode's project plugin directory, and materializes the `shizo.sh` wrapper
next to the binary if it is missing — writing that wrapper's path into the
installed plugin, which spawns it on every shell call. A bare release binary
thus self-installs completely. Then run opencode inside the nono sandbox like
any other shizo-gated agent:

```sh
shizo install opencode-plugin             # .opencode/plugins/shizo.js in the cwd
shizo install opencode-plugin --global    # $XDG_CONFIG_HOME/opencode/plugins/shizo.js (~/.config/... when unset)
```

A re-run is a no-op, though it still ensures the wrapper exists. The installed
file ends in a checksum marker, so after an upgrade that changed the plugin,
or if the binary moved, a re-run updates an untouched install in place. A stale
symlink from an older install is replaced by the regular copy; the replacement
is written to a temp file and renamed into place, so an existing plugin is
never missing or partially written. Any other existing file — a hand edit, a
copy without a marker, another tool's plugin — is refused, never overwritten;
remove it first.

The plugin runs the wrapper path this install materialized next to the binary
— `$HOME/.shizo/engine/shizo.sh` in a standard layout (`shizo info
--hook-command`). Set `SHIZO_HOOK` to use another wrapper path.

OpenCode reads agent skills from `.agents/skills` in the project, so `shizo
install agents-skill` installs the shizo setup and troubleshooting skill there
(see the README's *Agent skill* section). Its user-level directory is
`~/.config/opencode/skills` rather than `~/.agents/skills`, so for a global
install copy the rendered `SKILL.md` into `~/.config/opencode/skills/shizo/` or
use `npx skills add MKuckert/shizo --skill shizo -g`.

## Staleness warning

The installed plugin is a copy, so upgrading shizo does not update it. The copy
carries the sha256 of the source it was rendered from; after the first shell
call of a session is decided, it runs `shizo info --opencode-plugin-hash` on the
binary next to the wrapper and, on a mismatch, shows one warning naming the
reinstall command. A subagent runs in a session of its own and so warns
separately.

In 1.x the warning is a TUI toast; a headless run has nowhere to show it. The 2.x
server plugin API has no toast, so there it is a synthetic session message: it is
listed in the session, and the model sees it too, but it starts no turn.

The check is advisory. It runs once the call is already allowed or blocked and
never changes, skips, or delays a decision. When it cannot tell — no `shizo` next
to the wrapper, a binary without that key, a timeout, a `SHIZO_HOOK` that is not
an absolute path — it stays silent.

A plugin that does not send the project directory (see [Notes](#notes)) cannot be
judged by the right rules, so shizo denies its calls, and the reason names the
reinstall command. If OpenCode was started from inside a Claude Code session, the
hook cannot tell the two apart: it uses the inherited `CLAUDE_PROJECT_DIR`
instead, and with it that session's project rules. After upgrading shizo, re-run
`shizo install opencode-plugin` (with `--global` for a global install) and restart
OpenCode.

## Decisions

| Wrapper result | Plugin behaviour |
| --- | --- |
| deny (exit 2) | block; the model receives the reason as the tool error |
| ask | block; the model receives the reason — OpenCode's permission defaults are permissive, so falling through would run it unconfirmed, and this hook has no prompt of its own |
| allow | run the command (OpenCode's own permission flow still applies) |
| defer (empty stdout, `automode`) | OpenCode's permission flow decides |

Fail-closed: a wrapper that fails to start, exits unexpectedly, or emits
unparseable output blocks the call.

OpenCode's permission defaults are permissive — most permissions default to
`"allow"` — so the plugin blocks an `ask` rather than falling through: on a
stock install there is no prompt that would catch it. In `automode` the
unmatched fallthrough defers to OpenCode's permission flow, which on a stock
install runs the command without confirmation — shizo's `deny` rules still
block. To get an interactive gate, set the shell tool's `permission` to `ask`
in your OpenCode config; allow decisions then run unconfirmed (by design) and
everything else is blocked before the permission flow.

## Notes

- Only the shell tool is gated: it is named `shell` in 2.x and `bash` in 1.x
  (the rename ships with 2.0). OpenCode's `read`, `write`, and `edit` tools are
  not routed through shizo; confine them with the sandbox.
- The plugin sends the session directory as `project_dir`, which selects the
  `.shizo` that applies. The command's `workdir`, resolved against the session
  directory, is sent as `cwd`: it moves the base for relative command paths and
  redirect containment, but not the rules.
- If OpenCode fails to load the plugin (for example a future API change),
  shizo silently stops gating — check OpenCode's logs after upgrading.
