# Architecture

shizo is a static policy layer in front of the shell tool of coding agents. This page
explains the assumptions and decisions behind it, what it does not protect against, and
how the code is divided.
What happens to a single command is described in [Evaluation](EVALUATION.md);
[Rules](RULES.md) and the [glossary](GLOSSARY.md) cover the language.

```text
Claude Code, pi, OpenCode ─▶ shizo.sh ─┐            ┌─▶ load rules, check attestations
Codex ─────────────────────────────────┼─▶ adapter ─┼─▶ Decide()
Copilot CLI ───────────────────────────┘     ▲      └─▶ write log
                                             └──────── decision in the harness's format
```

## Assumptions

- **The agent runs inside an OS sandbox**, normally `nono`. The sandbox limits file and
  network access. It also keeps the engine, the global rules, the attestations, and the
  workspace files that decide what runs next read-only. shizo adds to this boundary and
  doesn't replace it. `sandbox nono` checks `NONO_CAP_FILE` to prevent running without
  one by accident.
- **Variables and functions don't persist between tool calls**, so rejecting them is
  practical.
- **The hook input's `cwd` is where the command runs**, so relative paths and redirects
  can be checked.

If a harness changes one of the last two, the checks that depend on it must be
revisited.

`cwd` is not fixed for a session. In Claude Code, a `cd` that ends inside the project or
an additional directory carries over to later calls and to subagents. In Codex and
OpenCode, the agent picks a `workdir` per call. So `cwd` says where a command runs, but
not whose rules apply. Those follow from the project directory, which each adapter takes
from a source the agent's commands can't change:

| Adapter | Project directory |
| --- | --- |
| Claude Code | `CLAUDE_PROJECT_DIR` in the hook's environment, unless the payload has a `project_dir` |
| pi, OpenCode | `project_dir` in the payload, sent by the extension or plugin |
| Codex | working directory of the hook process |
| Copilot CLI | `cwd` in the payload, since every command starts in the session directory |

A missing, empty, or relative project directory denies. Falling back to `cwd` would
silently drop the project's denies.

## Design choices

### Decisions

| Choice | Reason |
| --- | --- |
| Deny whatever can't be verified, including parse, rule, attestation, and wrapper failures | A gate that opens on errors can be opened by causing one |
| Three outcomes: `allow`, `ask`, `deny`; unmatched commands ask | Known-safe commands run without a prompt, and unknown ones still reach a human |
| Deny beats ask, ask beats allow, across both tiers | The result doesn't depend on the order of rules |
| A project rule overrides a stricter global rule that it lies within | The operator approves both tiers, so the more specific decision counts. The global rule keeps its effect and its reason everywhere else |
| Only a rule that provably lies within overrides | A broad project `allow` can't lift a restriction by accident: `allow git push ANY` leaves `deny git push HAS --force` in force |
| No global rule can be marked as final | The operator approves every override anyway. The price is that no global rule can say "never, in any project" |
| A project can deny unmatched commands with `default deny` | In an unattended session, an ask waits until someone returns, while a deny lets the agent go on |
| `deny` is the only value of `default` | `default allow` would allow every trusted program with any arguments, and `default ask` would say nothing new |
| Under `automode`, only unmatched commands defer | Explicit rules stay authoritative |
| One adapter per harness around a common `Decide()` | Quirks such as an auto-approved ask stay out of the policy |
| Rules can carry a reason | The agent learns what to do instead of trying variants |

### Reading commands

| Choice | Reason |
| --- | --- |
| Parse with [`mvdan.cc/sh/v3/syntax`](https://pkg.go.dev/mvdan.cc/sh/v3/syntax) | Strings and regular expressions can't tell an operator from quoted text or find nested commands. It is a current Bash parser in Go, without a Node, Python, or WASM runtime |
| Match argv tokens, with one `ANY` or `HAS` per rule | Matching stays linear, and spelling a flag differently doesn't help |
| Inspect substitutions; reject variables, arithmetic, brace expansion, assignments, and functions | Unknown values can't slip past a rule, and no command can change the environment of the next |
| Search `PATH` as Bash does, then require a trusted directory | shizo checks the program that will run and rejects programs planted earlier in `PATH` |
| Don't use `realpath`; deny `..` and a leading `~` in command paths | Rules name stable paths instead of versioned symlink targets |
| Limit redirects to `cwd`, `$TMPDIR`, `/tmp`, and three devices | Otherwise an allowed command could write to any file the sandbox leaves open. `/dev/null`, `/dev/stdout`, and `/dev/stderr` can't leak data |
| Deny relative paths and write redirects next to a `cd` | They would be checked against another directory than the one Bash uses |

### Policy and installation

| Choice | Reason |
| --- | --- |
| One required global tier and at most one project tier, without searching parent directories | Projects can add rules and override narrow parts of global ones. Moving to a subdirectory or worktree neither drops nor swaps them |
| Loosening directives are global only. `trust` in a project needs `project-trust under-cwd` and stays inside the project directory | A project can't change the execution boundary |
| `default deny` is project only | Whether work runs unattended depends on the project. The directive only tightens, as a project's `deny` rules do, so it needs no global opt-in |
| Hash the normalized tiers and check them on each command | Edits in the workspace have no effect until the operator approves them |
| Everything below `~/.shizo`, read-only in the sandbox | The agent can't replace the gate |
| A writable log directory is required | Every decision has a place to be recorded, although the agent could alter it |
| Embed docs, skill, wrapper, and extensions in the binary | A release download works without a source checkout |
| `golang.org/x/term` and a small menu of our own for `shizo add` | The binary that runs the hook links two small modules more, not the 25 or so of a prompt library |

## Self-protection

Protecting shizo is the sandbox profile's job, not the rules'. Besides `~/.shizo`, that
means every workspace file that decides what runs later: `.git` (its config can name an
fsmonitor or pager program that an allowed `git status` starts), the registration files
(`.claude/settings.json`, `.codex/hooks.json`, the pi and OpenCode plugin directories),
the project's `.shizo`, and scripts started outside the sandbox.

`nono` can't make part of a writable directory read-only. The [example
profile](SANDBOX.md#example-profile) therefore grants read access to the workspace and
write access only to named source directories and files. `shizo selfcheck` tries both
from inside the sandbox. Missing protection of `~/.shizo` or the engine is a failure.
For the workspace it is a warning, because layouts vary, and so is a path that can't be
inspected; `--strict` turns them into failures. A writable `.shizo` is only noted, since
any change breaks its attestation.

## Attestation boundary

A project tier can add allows, override global rules, and lies in the workspace, so deny
precedence alone is not enough. An [attestation](ATTESTATION.md) records the content
that the operator reviewed. Whenever the rules load under `sandbox nono`, shizo checks
the hash of each tier, the trusted `PATH` entries, and that the store can't be
overwritten, extended, or replaced through its parent directory. Unknown record versions
deny.

- **Project trust.** The hash includes every `trust` line that takes effect, so adding
  one breaks it. An ignored line grants nothing and is left out.
- **Overrides.** The hash includes every global rule that the project overrides. If the
  operator adds a global deny that an already approved project rule would lift, the project
  denies everything until it is attested again. Otherwise the deny would have no effect
  there and nobody would notice.
- **Default deny.** The hash includes the directive only where it is present: removing the
  line breaks the attestation, and tiers without it keep theirs. A `.shizo` that is
  deleted as a whole counts as no project tier, so its denies, this one included, rely on
  the sandbox to keep the file in place.
- **Merging drafts.** `edit --merge` writes rules that an agent may have drafted, so the
  confirmation must cover exactly what is written. It reads the draft and the tier once,
  shows the change with hidden characters spelled out, and records the approval from
  memory. It writes nothing without a terminal, inside the sandbox, or if the tier
  changed in the meantime.
- **Adding a rule.** `shizo add` goes through the same confirmation, so its menu can
  prepare a rule but not approve it. The confirmation takes a typed line, after the menu
  has given the terminal back and earlier input is dropped, so a stray Enter approves
  nothing.
- **Install root.** The hook takes it from the password database, not from `$HOME` or
  `$SHIZO_DIR`, which the agent might control. Operator commands honor both variables.
- **Without a sandbox**, `dangerously-none` skips attestation: a process that can edit
  both rules and records makes the check meaningless. Global rules can't be overridden
  there, since a cloned repository could otherwise bring a `.shizo` that lifts them.

## Residual risks

### Commands that hide what they run

- **Interpreters.** Allowing `bash`, `python`, or `node` can allow anything, through
  flags such as `-c` or through stdin. `STDIN` rules cover the second way, for
  one program or for all (`deny STDIN ANY`), but can't judge the content.
  `curl x | { python3; }` always denies, since the command that reads the input can't be
  identified.
- **Exec wrappers.** Rules see only the wrapper: `nice git push --force` doesn't match
  `deny git push HAS --force`, and `allow timeout ANY` allows everything behind
  `timeout`. The starter rules deny the common wrappers. They are ordinary rules, unlike
  the unconditional denial of `env` or `xargs`, so that they can give a reason and an
  operator can remove one and accept the risk. Other wrappers, and tools that can start
  programs (`find -exec`, `ssh`, `docker`), are up to your rules. The Bash keyword
  `time` is syntax, and the command after it is checked.
- **Unlisted flags.** `HAS` blocks only the flags you name, as you spell them. Many
  programs also accept shortened long flags, such as `--recurs` for `--recursive`.
- **Globs.** Rules match before Bash expands globs and `~`. `git reset --har[d]` becomes
  `--hard` once the agent has created a file of that name, and no `HAS` rule sees it.
  Globs stay allowed because ordinary commands need them. Only the safe builtins treat
  them as suspicious, since a file named `-v` would turn `printf -[v]` into an
  assignment.
- **Builtins with a program of the same name.** Bash runs its own `type` or `kill` even
  if a trusted program exists, so a rule for the program also allows the builtin.
  Builtins that assign variables, run code, or change shell state are always denied; the
  rest are considered harmless.
- **Aliases.** If `python` is a symlink to `python3`, `deny python3 ANY` doesn't cover
  it. Resolving symlinks would add races between check and use. The starter rules deny
  the known names one by one.
- **Other shells.** Commands are parsed as Bash and checked against Bash 3.2, 5.2, and
  5.3. What these versions end differently is denied. shizo doesn't know which shell the
  harness uses, and others such as zsh are not covered.

### Files the agent can write

- **Workspace files.** An allowed `echo` can redirect into any file below `cwd`,
  including `.git/config` and `.claude/settings.json`, unless the sandbox keeps them
  read-only. The check compares paths as text, so a redirect through a symlink below
  `cwd` writes wherever the link leads.
- **Planted repositories.** An allowed `git` trusts the configuration of whichever
  repository it finds, and only the workspace's `.git` is read-only. In any writable
  directory, the agent can create a repository with plain file writes, even without a
  `.git` entry. `cd src/x && git status`, or `git status` with `src/x` as its `workdir`,
  then runs its `core.fsmonitor` program: inside the sandbox, but past all rules.
  Denying `cd` doesn't help, since the `cd` can be an earlier call or missing
  altogether. If your rules already allow running code from writable directories, such
  as a test runner, you lose nothing further. Otherwise add `ask git ANY` to the global
  tier, which beats every allow that doesn't [override](RULES.md#project-overrides) it.
- **Changeable `PATH` entries.** The [check](EVALUATION.md#changeable-path-entries) sees
  only what the agent can create at that moment.
  - A directory the agent owns with mode `0555` looks read-only until an allowed `chmod`
    opens it. This matters where the sandbox grants write access to a directory but not
    to its parent, as it usually does for the workspace: an agent that may run `chmod`
    can close the workspace and an entry in it with one call and reopen both with the
    next.
  - A missing entry counts as safe if no file can be created next to it. A sandbox that
    grants a path that doesn't exist yet lets the agent create it unnoticed.
  - In a read-only entry, a file of the command's name that isn't executable yet, or a
    dangling symlink, isn't noticed, although the agent may be able to change the file
    or create the target.
  - Trusted directories aren't checked; keeping them read-only is up to you.
  - `shizo test` and `shizo add` can't predict this denial outside the sandbox.
- **Logs.** The agent can alter the decision logs, so they are no evidence.
  `SHIZO_DEBUG` also records raw input, which may contain secrets.

### Trust and attestation

- **Attestation detects changes and doesn't prevent them.** It relies on the sandbox to
  keep the store read-only. Root bypasses file permissions, so `sandbox nono` rejects
  root. Each project tier needs one approval per machine.
- **`project-trust under-cwd` accepts supply-chain risk.** Attestation covers the line
  `trust node_modules/.bin`, not the programs. A poisoned dependency, or a file the
  agent writes itself, runs under your allow rules.
  - Under `dangerously-none`, the agent can add the `trust` line as well.
  - The directory may be a symlink that leads out of the project. `shizo validate` warns
    about it, but the hook doesn't notice a later swap.
  - `allow git status ANY` also allows a `git` in a project-trusted directory, called by
    its path or, if `PATH` lists that directory first, by name. The approved `PATH`
    entries don't include project directories, so such a change of order goes unnoticed.
  - `off` avoids all this. With the gate on, tools of the project stay at ask if you
    write no allow rule for them and use absolute paths for system tools, as in
    `allow /usr/bin/git status ANY`.
- **Worktrees.** A session keeps its project's rules in a worktree it enters midway
  (Claude Code's `EnterWorktree`, or a subagent with `isolation: worktree`). The
  worktree's `.shizo` isn't read, and a relative `trust` points to the original
  checkout.

### Harnesses

- **Automode** leaves unmatched commands to the harness. Claude Code's classifier then
  decides instead of you. OpenCode allows most things by default, so there an unmatched
  command usually runs without a prompt. Deny rules still block, and so does a project's
  `default deny`.
- **Timeouts.** Claude Code and Copilot CLI drop a hook that takes too long and continue
  with their own permissions. shizo denies when loading the rules takes longer than
  15 seconds, for example because the `.shizo` is a named pipe. This only helps if the
  harness waits clearly longer than that, so don't set a shorter timeout for the hook. The
  steps after that, and the log, have no such limit.

### Legitimate commands that are denied

- **Heredocs**, and with them the common `git commit -m "$(cat <<'EOF' …)"`. Finding
  their end would mean reimplementing the rules of every Bash version. A quoted
  multi-line argument or `git commit -F` does the same.
- **Assignments and dynamic words**, such as `FOO=1 make`, `git commit -m "$MSG"`,
  `for f in a b; do …; done`, `mkdir -p src/{a,b}`, and `printf $'a\tb'`. The last could
  be decoded, but its rare use isn't worth the extra code.

## Validation

`shizo validate` uses the parser of the hook but continues after an error to report all
of them. Its warnings are cautious: it reports only rules that provably have no effect.
`shizo add` leaves out a rule only if a single existing rule decides every command it
matches at least as strictly and isn't overridden for any of them. It doesn't detect
that several rules together do.

The binary trusts no directory on its own; your rules have to fit your machine. Don't
trust directories that others can write to, and note that package managers may install
programs elsewhere than where their links are.

## Packages

The code that decides is a package of its own, `src/gate`. Everything around it, in
`src`, brings commands in, carries decisions out, or helps the operator. In both
diagrams, an arrow means "uses":

```text
                          src/main.go
                 ┌─────────────┴─────────────┐
                 ▼                           ▼
   ┌─ hook ─────────────────┐   ┌─ operator commands ──────────┐
   │ harness*.go   adapters │   │ add, edit, attest, validate  │
   │ log.go        log      │◀──│ test, selfcheck, info        │
   │ paths.go      layout   │   │ install, docs                │
   └─────────────┬──────────┘   └────────────┬─────────────────┘
                 └─────────────┬─────────────┘
                               ▼
   ┌─ src/gate ──────────────────────────────────────────────────┐
   │ command + cwd + rules + environment ─▶ decision and reason  │
   └───────────────────────────┬─────────────────────────────────┘
                               ▼
                     mvdan.cc/sh/v3/syntax
```

- **`gate` uses nothing from `src`.** The compiler rejects an import in that direction,
  and a test lists every package `gate` may import; `net` and `os/exec` are not among
  them. The code that decides can be read and tested without the menus and installers
  around it.
- **The hook doesn't use the operator commands.** Some of them use the hook's files:
  `shizo test` reads the same payloads and prints the same log lines, and `info` and
  `selfcheck` look up the same log directory.
- **A decision is made in one place.** `gate.Decide` answers for the hook, for
  `shizo test`, and for the preview of `shizo add`. Adapters only translate that decision,
  and an outcome that was never set reaches them as a deny.
- **`gate` tells a tier from a policy.** A `Tier` is one parsed file: what `validate`
  checks and `attest` records. `Merge` puts the global and the project tier together into
  a `Policy`, and only a `Policy` can decide.
- **Tooling asks `gate` about rules and words the answers itself.** `add`, `edit --merge`,
  and `validate` use the parser of the hook, and `gate` answers whether one rule covers,
  overlaps, or overrides another, because that depends on how tokens match. So what they
  show is what the hook does. Which of it is worth a warning, a note, or a menu entry is
  up to `src`, outside the code that needs the closest review.

Within `gate`, `policy.go` puts the steps of the [evaluation](EVALUATION.md) together:

```text
                              policy.go
        ┌────────────────┬────────┴───────┬────────────────┐
        ▼                ▼                ▼                ▼
   ┌─ command ───┐  ┌─ program ─────┐  ┌─ tiers ──────────┐  ┌─ rule ───┐
   │ extract.go  │  │ resolve.go    │  │ rules.go         │  │ match.go │
   │ boundary.go │◀─│ path_probe.go │◀─│ override.go      │─▶│          │
   │             │  │ environ.go    │  │ render.go        │  │          │
   │             │  │               │  │ attest_record.go │  │          │
   │             │  │               │  │ attest_verify.go │  │          │
   │             │  │               │  │ paths.go         │  │          │
   └──────▲──────┘  └───────────────┘  └────────┬─────────┘  └──────────┘
          └─────────────────────────────────────┘
```

| Part | Answers | Uses |
| --- | --- | --- |
| command | Which programs would Bash start, with which arguments? | only the shell parser |
| program | Which file is behind a name, and can the agent replace it? | command, for the placeholders of unresolved words and the flags of `test` |
| rule | Does this rule match these arguments? | nothing |
| tiers | Which rules apply, and did the operator approve them? | command, to read the words of a rule as Bash would; program, for the trusted `PATH` entries and the sandbox check; rule |

Apart from `paths.go`, the files of the tiers depend on each other in a circle, so they
stay together: loading the rules checks their attestation, the attestation hashes the
rules together with the overrides, and the overrides follow from the loaded rules.
