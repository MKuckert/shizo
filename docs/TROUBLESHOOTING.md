# Troubleshooting

Start with the reason. It names the rule or check that decided, for every command
involved. To reproduce a decision outside the sandbox:

```sh
shizo test --assume-sandboxed 'git push'
```

## Every command is denied

| Reason | What to do |
| --- | --- |
| `sandbox gate: … NONO_CAP_FILE is unset` | Start the harness inside `nono` ([Sandbox](SANDBOX.md)). |
| `sandbox nono requires a non-root user` | Run the harness as a normal user. |
| `… rules unreadable` | Create the file, or grant read access in the sandbox. |
| `malformed rule line`, `directive after rules`, `duplicate …`, `unknown directive`, `default must be deny`, `default belongs in the project's .shizo` | Run `shizo validate`, fix the line, and attest again. |
| `unknown directive: stdin …` | Rules restrict piped input: replace `stdin ask` with `ask STDIN ANY` and `stdin deny` with `deny STDIN ANY`, both below the directives. Delete `stdin allow`, and any `stdin` line in a project's `.shizo`. Then attest again. |
| `loading the rules took longer than 15s` | Check that the rule files are regular files on a disk that responds, and shorten a very long one. |
| `project rules are larger than 256 KiB` | Shorten the project's `.shizo`, and attest it again. |
| `… rules not attested`, `… rules changed since attestation` | Review `shizo attest --diff`, then run `shizo attest`. Add `--global` to both for the global rules. |
| `… attestation schema/norm-version mismatch` | shizo's format has changed. Attest again. |
| `PATH (trust-dir subset) changed` | The harness starts with other trusted `PATH` entries than you approved. Review `shizo attest --diff --global`, then run `shizo attest --global` with the same `PATH`. |
| `attestation store is writable in-sandbox` | Make `~/.shizo` read-only in the sandbox profile. |
| `log directory … is not writable` | Grant write access to `~/.shizo/logs`. |
| `project directory is missing or not absolute` | pi, OpenCode: rerun `shizo install` and restart. Claude Code: `CLAUDE_PROJECT_DIR` is missing in the hook's environment. |
| `shizo failed (exit …)` | shizo crashed or is missing next to `shizo.sh`. See `~/.shizo/logs/shizo.log`. |

## One command is denied or asks

| Reason | What to do |
| --- | --- |
| `no rule matches: …` | Allow it with `shizo add "<command>"`, or leave it at ask. |
| `no rule matches: … — this project denies unmatched commands; …` | The project's `.shizo` says [`default deny`](RULES.md#unattended-projects). Allow the command with `shizo add "<command>"`, or remove the directive with `shizo edit`. |
| `ask rule: …` | An `ask` rule wants a confirmation. It also beats an `allow`, unless a project rule [overrides](RULES.md#project-overrides) it. |
| `denied by rule: …` | Follow the text after ` — `. A project can lift a global deny only with a rule that [lies within it](RULES.md#project-overrides). |
| `command not found in PATH: …` | The harness's `PATH` lacks the program's directory. |
| `command resolves outside trusted directories: …` | Add `trust <directory>` to the global rules if it is safe. |
| `PATH entry … is not an absolute directory` | Remove empty and relative entries from the `PATH` the harness starts with. |
| `PATH entry … can be changed inside the sandbox` | Move the entry behind the trusted directories, or make it read-only in the profile. |
| `command '…' is unconditionally denied` | No rule can allow it. Run the program directly. |
| anything else | The command's form can't be verified. [Rewrite it](RULES.md#structural-denials). |

Codex, Copilot CLI, and OpenCode get a denial instead of an ask. The fix is the same.

## Commands run although they should be denied

- Let the agent run `eval true`. If it runs, the harness doesn't call shizo. Check the
  registration and restart the harness.
- Check that a rule matches: `shizo test` names it in square brackets. `git push` in a
  rule doesn't match `git -C . push`, and `deny rm HAS -rf` doesn't match `rm -r -f`.
- If the harness's hook times out, it drops the hook and continues with its own
  permissions.

## Logs

Each decision is one line in `~/.shizo/logs/YYYY-MM-DD.jsonl`. To list what a project
was denied or asked for on one day:

```sh
jq -r 'select(.project_dir == "/home/me/app" and .decision != "allow")
  | [.decision, .command, .reason] | @tsv' ~/.shizo/logs/2026-12-25.jsonl
```

The [agent skill](GETTING_STARTED.md#agent-skill) can review the logs and draft rules
from them. The [log format](EVALUATION.md#logging) describes all fields.

`SHIZO_DEBUG=1` also copies the raw hook input to `logs/stdin.log`. It can contain
secrets, so use it briefly and delete the file.

## Recover

The agent can't repair rules it can't write, so work outside the sandbox: fix them with
`shizo edit --global`, or [turn shizo off](GETTING_STARTED.md#turn-it-off) by removing
its registration.
