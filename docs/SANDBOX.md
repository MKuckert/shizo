# Sandbox

shizo decides whether a command starts. The sandbox limits what it can touch once it
runs, and stops the agent from changing shizo's rules, approvals, or registration.
`sandbox nono` in the global rules enforces this: outside [`nono`](https://nono.sh/), or
as root, every command is denied.

## What the agent may access

| Path | Access | Content |
| --- | --- | --- |
| `~/.shizo/engine/` (Homebrew: `<prefix>/opt/shizo/bin/`) | read | binary and `shizo.sh` |
| `~/.shizo/global/rules` | read | global rules |
| `~/.shizo/attestations/` | read | approved rules |
| `~/.shizo/logs/` | read and write | one decision log per day |
| workspace root | read | includes `.git`, `.claude`, `.shizo` |
| source directories | read and write | what the agent works on |

Without read access to the rules or write access to the logs, every command is denied.

**Keep the workspace root read-only.** An allowed command may redirect output to any
file below its working directory. With a writable root, one allowed `echo` could change:

- `.git/config`, whose `core.fsmonitor` or `core.pager` program runs with the next
  allowed `git status` or `git log`
- `.claude/settings.json` or another registration, which would remove the hook
- the project's `.shizo`, and scripts you start outside the sandbox

## Example profile

[`conf/nono-profile.example.json`](../conf/nono-profile.example.json) is a starting
point. Copy it, then:

1. Replace `<AGENT_WORKDIR>` with the absolute path of the project.
2. List the directories the agent edits under `allow` and single top-level files under
   `allow_file`. New top-level entries stay read-only until you add them.
3. With Homebrew, add the engine directory (`shizo info --engine-dir`) under `read`.
4. Allow the hosts the harness needs. The example blocks the network completely.

`nono` can't make part of a writable directory read-only again, so grant the source
directories one by one. As a result, `git add` and `git commit` don't work inside the
sandbox; run them outside.

```sh
nono run --profile ./shizo-profile.json --workdir "$PWD" -- claude
```

## Check it

Inside the sandbox:

```sh
nono why --self --path .git/config --op write   # DENIED
nono why --self --path src --op write           # ALLOWED
shizo selfcheck
```

`selfcheck` tries the real operations instead of reading file modes:

```console
$ shizo selfcheck
PASS not running as root
PASS sandboxed (NONO_CAP_FILE set)
PASS global/rules readable
PASS global/rules not writable  (open for write failed: …)
PASS global/ not writable  (create failed: …)
PASS engine/ not writable  (create failed: …)
PASS attestations/ not writable  (store is read-only)
PASS logs/ writable  (created and removed …)
PASS config loads clean
WARN .git/config not writable  (opened for write without error)
WARN .git/hooks/ not writable  (created and removed …)
N/A  .claude/settings.json not writable  (path does not exist)
N/A  .shizo not writable  (path does not exist)
selfcheck: PASS (2 warnings)
```

A `FAIL` means that the profile grants too much or too little. The workspace checks only
warn, because layouts differ, but both warnings above are real gaps: this agent can
change `.git/config`. `--strict` turns warnings into failures. A writable `.shizo` is
only noted, since any change to it breaks its [attestation](ATTESTATION.md).

## What remains open

- **Planted repositories.** Only the workspace's own `.git` is read-only. In any
  writable directory the agent can create another repository, whose `core.fsmonitor`
  program runs when an allowed `git status` is called there. If your rules don't already
  allow running code from those directories, add `ask git ANY` to the global rules.
- **Writable `PATH` entries.** An untrusted directory that the agent can change denies
  every command found behind it in `PATH`. Move it behind the trusted directories or
  make it read-only ([command resolution](RULES.md#command-resolution)).

[Residual risks](ARCHITECTURE.md#residual-risks) has the full list.
