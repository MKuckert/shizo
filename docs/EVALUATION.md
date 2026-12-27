# Evaluation pipeline

Each command an agent wants to run passes these steps in order. This page explains what
each step checks and why; [Rules](RULES.md) covers how to write rules and
[Troubleshooting](TROUBLESHOOTING.md) what to do about a denial.

| Stage | Steps | Denies when |
| --- | --- | --- |
| Set up | [1–3](#set-up) | the input, the rules, or the sandbox are not in order |
| Parse | [4–8](#parse) | the command's meaning isn't certain before it runs |
| Decide | [9–11](#decide) | a program can't be verified, a deny rule matches, or no rule matches under `default deny` |
| Contain and report | [12–13](#contain-and-report) | output goes to a file outside the allowed directories |

For `cd src && git log | head -5` under the starter rules, that means: the text parses
into three commands; `cd` is a safe builtin; `git` and `head` resolve to `/usr/bin`;
`git log` matches an allow rule and `head -5` matches none. The strictest verdict is
ask, so the whole command asks.

A failure in steps 1 to 4, or a form that steps 5 or 8 reject by its syntax alone, ends
the evaluation at once. Otherwise every command gets its verdict, so that the reason can
name each one that was denied.

## Set up

1. **Read input.** Malformed hook JSON and a missing or empty command deny.
2. **Load policy.** The global tier is required, the project tier optional. The latter
   is read from the session's [project directory](ARCHITECTURE.md#assumptions), not from
   the command's `cwd`; a project directory that is missing or not absolute denies. So
   does any tier that is unreadable or malformed. Under `sandbox nono`, each tier must
   match its [attestation](ATTESTATION.md), and the trusted `PATH` entries must match
   the approved ones. A slow evaluation could outlast the
   [harness's timeout](ARCHITECTURE.md#harnesses), so a project tier above 256 KiB denies,
   overrides are looked for only after a first comparison with the attested rules, and
   loading that takes longer than 15 seconds denies.
3. **Check sandbox.** `sandbox nono` requires `NONO_CAP_FILE` and a non-root user. Only
   `sandbox dangerously-none` in the global tier turns this off.

## Parse

4. **Parse Bash.** A syntax error denies, with its position.
5. **Walk the syntax tree.** Commands and redirects are collected from lists, pipelines,
   substitutions, subshells, loops, conditionals, and cases. Three kinds of forms deny
   here:
   - **Function declarations**, since a function can shadow a trusted name.
   - **Forms that Bash may end earlier than the parser**, since Bash would run the rest
     unchecked: every heredoc, whose end depends on quoting, substitutions, and the Bash
     version; backquotes inside backquotes; comments inside a substitution, whose
     parentheses Bash 3.2 counts; and a backslash before a CR LF line ending.
     `${ cmd; }` and `${|cmd; }` are only allowed on one line without quotes,
     backslashes, `#`, `<<`, or an inner `}`: before Bash 5.3, shells end it at the
     first unquoted `}`, so `${ cmd # } | evil` would run `evil`. A here-string (`<<<`)
     is a single word and allowed.
   - **Stdin into a compound command** (group, subshell, loop, conditional), since the
     command that reads it can't be identified. Simple commands behind a pipe or with
     `<`, `<<<`, or `<>` are marked as stdin-fed for step 11.
6. **Resolve words.** Literal and quoted words become tokens. Backslashes are removed
   from arguments and rules, so `--ha\rd` can't dodge a rule for `--hard`. The command
   name keeps its backslashes, so `\g\i\t` finds no program. A command or process
   substitution becomes `<subst>`, and its content is checked on its own. Brace
   expansions (`{--hard,}`, `{1..3}`), escapes in `$'…'`, and `$"…"` can't become
   tokens, because the command would see another word than the rules.
7. **Reject dynamic words.** Words that can't be resolved deny. Parameter and arithmetic
   expansions deny in every word, including redirect targets, `[[ ]]` operands, `case`
   words, and loop lists: their values are unknown, and `${X:=v}` and `$((X=v))` even
   assign.
8. **Reject assignments.** A later command would inherit the variable: after
   `export PATH=/tmp/evil`, `git status` runs another `git`. This covers prefixes
   (`FOO=1 cmd`), bare assignments, declaration builtins, `let`, `(( … ))`, `for` and
   `select`, `coproc`, `{varname}` redirects, and an argument shaped like `{arr[…]}`
   next to a redirect. It also covers `[[ ]]` with `-v`, `-R`, or an arithmetic
   comparison, `printf -v`, `printf` with `%n`, and `test` or `[` with `-v` or `-R`. An
   argument of these builtins that could expand to such a form, a `<subst>` or an
   unquoted glob such as `-[v]`, counts too (for `printf`, only the first argument and
   the format after `--`).

## Decide

9. **Apply unconditional denials.** Commands that hide another command (`eval`, `env`,
   `sudo`) and builtins that change variables, lookup, or shell state (`read`, `hash`,
   `set`, `export`) deny by name. This happens before step 10 because Bash runs the
   builtin even if a trusted program of the same name exists, and because
   `'export' PATH=x` passes step 8 but still runs the builtin.
10. **Resolve commands.** [Safe builtins](RULES.md#command-resolution) are accepted.
    Every other command must be an executable in a trusted directory: a global one or,
    under `project-trust under-cwd`, one that the project trusts inside its project
    directory.
    - **Paths** with a `..` component or a leading `~` deny. The kernel follows symlinks
      before it applies `..`, and Bash expands `~`, so another file may run than the one
      checked.
    - **Relative paths** deny if the command contains a `cd` anywhere, even in a loop or
      subshell, since Bash would look elsewhere.
    - **Bare names** are searched in `PATH` order. An entry that isn't absolute or
      contains `..` denies, unless an earlier entry provides the command. Bash resolves
      such entries from its current directory, which a `cd` moves, so this doesn't
      depend on what is there now.
    - **Changeable entries** deny, too; see [below](#changeable-path-entries).
11. **Match rules.** A bare command name in a rule is compared with the file name of the
    resolved path, an absolute one with the whole path. A global deny or ask is skipped
    if a project rule that [overrides](RULES.md#project-overrides) it matches the
    command, too. All denies are checked first, then asks, then allows. No match counts
    as ask, or as deny if the project tier says
    [`default deny`](RULES.md#unattended-projects). `STDIN` rules only match stdin-fed commands,
    and an allowed stdin-fed command gets the value of the `stdin` directive.

### Changeable PATH entries

All commands are resolved before the first one runs. `cp payload bin/git && git status`
could therefore plant a program after the check, and so could a background process or a
parallel call. Under `sandbox nono` and inside the sandbox, a bare name denies if the
agent can change an untrusted `PATH` entry before the directory that provides the
command.

The hook runs with the agent's rights, so it tries: it creates a randomly named file in
the entry and in every directory above it, and removes it again. It does this at most
once per directory and call. Directories that a symlink leads through count, too.

| Result | Meaning |
| --- | --- |
| `EACCES`, `EPERM`, `EROFS` | not writable |
| `ENOENT`, `ENOTDIR` | nothing there, so only the directories above count; a dangling symlink denies |
| file created, or any other error | deny |

Trusted entries, entries behind the one that provides the command, safe builtins, and
names with a `/` aren't tested. [Residual risks](ARCHITECTURE.md#residual-risks) list
the limits.

## Contain and report

12. **Contain writes.** A redirect may write below `cwd`, `$TMPDIR`, or `/tmp`, or to
    `/dev/null`, `/dev/stdout`, or `/dev/stderr`. The target must be literal, without an
    unquoted glob or leading `~`. `>& target` counts as a write unless the target is a
    file descriptor (`2>&1`, `>&-`). If the command contains a `cd`, every write
    redirect denies. Reading is not restricted.
13. **Aggregate and report.** The verdicts become one decision and one log record.

The code is the package `src/gate`; [Packages](ARCHITECTURE.md#packages) shows how its
files depend on each other.

## Aggregation

Each command in a pipeline, list, or substitution gets its own verdict. The strictest
one wins:

> `deny` > explicit `ask` > unmatched > `allow`

The two middle levels both report `ask`. They differ only under `returntype automode`,
where an unmatched command defers to the harness and an `ask` rule still asks. Under
`default deny`, an unmatched command has the verdict deny, so it also wins over an `ask`
rule and never defers.

The reason names every command with the winning verdict, in order and separated by `; `:

```text
no rule matches: curl z; ask rule: ask rm ANY
```

You, or the agent rewriting the command, thus see every culprit at once. Commands with a
weaker verdict are left out. A denied redirect, or an expansion outside the arguments,
is named only if no command denied.

A rule's own [reason](RULES.md#reasons) follows the rule after ` — `. If a command
matches several deny rules (or several ask rules), the first is named, and so is every
other one that has a reason. Repeated entries and texts appear once. Under
`default deny`, a fixed text takes this place behind the first unmatched command:

```text
no rule matches: curl z — this project denies unmatched commands; use an allowed command, or continue without it and tell the user at the end
```

## Logging

Hook mode appends one object per invocation to `$HOME/.shizo/logs/YYYY-MM-DD.jsonl`:

```json
{
  "ts": "<RFC3339>",
  "session_id": "...",
  "cwd": "/path/to/project/src",
  "project_dir": "/path/to/project",
  "command": "<raw>",
  "commands": [
    { "argv": ["git", "status"], "resolved": "/opt/homebrew/bin/git", "decision": "allow", "rule": "allow git status ANY" }
  ],
  "decision": "allow",
  "reason": "..."
}
```

| Field | Content |
| --- | --- |
| `cwd` | the command's working directory |
| `project_dir` | the session's project directory, which selects the project tier |
| `commands` | one entry per command, with its tokens, program, verdict, and matched rule without its reason. A deny with a program but no rule comes from `default deny` |
| `reason` | the full reason, including the rule's text |
| `ignored_directives` | project-tier lines without effect, such as a `trust` line that isn't permitted |

`cwd` and `project_dir` are left out when unknown, and `ignored_directives` when empty
or when the rules failed to load. `shizo test --json` prints the same format, with an
empty `session_id`.

If the log directory isn't writable, every command is denied: `shizo.sh` checks this for
Claude Code, pi, and OpenCode, and shizo itself for Codex and Copilot CLI. A failed
write after the decision doesn't change it.
