# pi coding agent integration

[`src/pi-shizo.ts`](../src/pi-shizo.ts) is a pi extension that gates every
`bash` tool call through the same `shizo.sh` wrapper Claude Code uses (see
[`CLAUDE_CODE_HOOKS.md`](CLAUDE_CODE_HOOKS.md)). It subscribes to pi's
`tool_call` event, so the policy pipeline in [`EVALUATION.md`](EVALUATION.md) is
unchanged.

## Install

`shizo install pi-extension` copies the extension embedded in the binary into
pi's extension directory, and materializes the `shizo.sh` wrapper next to the
binary if it is missing — writing that wrapper's path into the installed
extension, which spawns it on every `bash` call. A bare release binary thus
self-installs completely. Then run pi inside the nono sandbox like any other
shizo-gated agent:

```sh
shizo install pi-extension             # .pi/extensions/shizo.ts in the cwd
shizo install pi-extension --global    # ~/.pi/agent/extensions/shizo.ts
```

A re-run is a no-op, though it still ensures the wrapper exists. The installed
file ends in a checksum marker, so after an upgrade that changed the extension,
or if the binary moved, a re-run updates an untouched install in place. A stale
symlink from an older install is replaced by the regular copy; the replacement
is written to a temp file and renamed into place, so an existing extension is
never missing or partially written. Any other existing file — a hand edit, a
copy without a marker, another tool's extension — is refused, never overwritten;
remove it first.

The extension runs the wrapper path this install materialized next to the
binary — `$HOME/.shizo/engine/shizo.sh` in a standard layout (`shizo info
--hook-command`). Set `SHIZO_HOOK` to use another wrapper path.

pi reads agent skills from `.agents/skills` in the project and
`~/.agents/skills` for the user, so `shizo install agents-skill [--global]`
installs the shizo setup and troubleshooting skill alongside the extension
(see the README's *Agent skill* section).

## Staleness warning

The installed extension is a copy, so upgrading shizo does not update it. The
copy carries the sha256 of the source it was rendered from; at session start it
runs `shizo info --pi-extension-hash` on the binary next to the wrapper and, on
a mismatch, shows one `ctx.ui.notify` warning naming the reinstall command.
`/reload` continues the session and does not check again.

The check is advisory. It runs beside the gate and never changes, skips, or
delays a decision. When it cannot tell — no `shizo` next to the wrapper, a binary
without that key, a timeout, a `SHIZO_HOOK` that is not an absolute path — or
there is no UI to warn in, it stays silent.

An extension that does not send the project directory (below) cannot be judged by
the right rules, so shizo denies its calls, and the reason names the reinstall
command. If pi was started from inside a Claude Code session, the hook cannot tell
the two apart: it uses the inherited `CLAUDE_PROJECT_DIR` instead, and with it that
session's project rules. After upgrading shizo, re-run `shizo install pi-extension` (with
`--global` for a global install) and restart pi.

## Decisions

| Wrapper result | Extension behaviour |
| --- | --- |
| deny (exit 2) | block; the model receives the reason as the tool result |
| allow | run the command |
| ask | `ctx.ui.confirm` showing the reason (every segment that needs approval) above the command; decline blocks |
| defer (empty stdout, `automode`) | treated like ask |

Fail-closed: a wrapper that fails to start, exits unexpectedly, or emits
unparseable output blocks the call. Without a UI (`ctx.hasUI` false) there is
nobody to confirm, so ask and defer block.

pi runs every command in the fixed session directory. The extension sends it both
as `cwd` and as `project_dir`, which selects the `.shizo` that applies.

Only `bash` is gated. pi's `read`, `write`, and `edit` tools are not routed
through shizo; confine them with the sandbox.
