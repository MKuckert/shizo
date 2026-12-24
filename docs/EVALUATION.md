# Evaluation pipeline

Every Bash invocation passes through this ordered, fail-closed pipeline. A deny
short-circuits later work. Rule details are in [`RULES.md`](RULES.md); hook I/O
is defined by [`CLAUDE_CODE_HOOKS.md`](CLAUDE_CODE_HOOKS.md).

1. **Read input.** Malformed hook JSON and a missing or empty command deny.
2. **Load policy.** The global tier is required; the project tier is optional
   and read from the session's
   [project directory](ARCHITECTURE.md#assumptions), not from the command's
   `cwd`. A project directory that is missing or not absolute denies.
   Any unreadable or malformed present tier denies everything. Under `sandbox
   nono`, each tier must match its attestation (a project tier's hash covers
   its honored `trust` lines) and the global trusted-`PATH` snapshot must match
   the live environment.
3. **Check sandbox.** `sandbox nono` requires `NONO_CAP_FILE`. Only the global
   `sandbox dangerously-none` directive disables this check.
4. **Parse Bash.** A `mvdan.cc/sh/v3/syntax` parse error denies with its source
   position and message.
5. **Walk the complete AST.** Commands and redirects are collected from lists,
   pipelines, substitutions, subshells, loops, conditionals, cases, and function
   bodies. Any function declaration denies because it can shadow a trusted name.
   A `${ cmd; }` or `${|cmd; }` substitution denies unless it is a single line
   without quotes, backslashes, `#`, `<<`, or an inner `}`: shells before Bash
   5.3 end it at the first unquoted `}`, so `${ cmd # } | evil` would run `evil`
   there while the parser sees a comment.
   Other constructs deny when Bash may end them earlier than the parser, since
   the text after Bash's end would run unchecked: every heredoc (`<<`, `<<-`),
   whose closing line depends on quoting, substitutions, and the Bash version;
   backquotes nested in backquotes; comments inside a substitution (Bash 3.2
   counts their parentheses); and a backslash before a CR LF line ending, which
   is no line continuation in Bash. A here-string (`<<<`) is a single word and
   stays allowed.
   Stdin-fed commands are identified: the right-hand side of a pipe and commands
   with an fd 0 redirect (`<`, `<<<`, `<>`) are marked. When stdin
   feeds a compound command (block, subshell, loop, conditional) rather than a
   simple `CallExpr`, the entire invocation is denied because the receiving
   command is not statically identifiable.
6. **Resolve words.** Literals, single-quoted words, and fully literal
   double-quoted words become argv tokens. Backslash escapes are removed from
   arguments and from rule tokens, so `--ha\rd` and `--hard` are the same token
   and a `HAS` rule cannot be dodged by respelling the flag; `argv[0]` keeps its
   backslashes so `\g\i\t` faces path resolution as written and fails to
   resolve. Command and process substitutions become `<subst>` in the outer argv
   while their contents are checked independently. Words that bash rewrites
   before the command sees them cannot become tokens: an unquoted brace
   expansion (`{--hard,}`, `{1..3}`; `{}` is literal) and an ANSI-C string with
   a backslash escape (`$'--har\x64'`) or a locale string (`$"…"`) are
   unresolvable, because each would reach a `HAS` rule spelled differently from
   the flag it runs as. Unquoted glob characters are recorded per argument for
   step 8.
7. **Reject dynamic words.** Unresolvable argv words deny, and parameter and
   arithmetic expansions deny wherever they occur, because their values are
   unknown during policy evaluation and because `${X:=v}` and `$((X=v))`
   assign. That covers every word, not only argv: redirect targets, `[[ ]]`
   operands, `case` words, and loop lists.
8. **Reject assignments.** Assignment prefixes and bare assignments deny; they
   can alter execution without appearing in the matched argv. So does every
   other form that assigns a variable a later segment inherits — `export
   PATH=/tmp/evil; git status` would run an attacker's `git`: declaration
   builtins (`export`, `declare`, …), `let`, `(( … ))`, `for`/`select` loops,
   `coproc`, `{varname}` redirects, `[[ ]]` arithmetic comparisons and
   `-v`/`-R` tests, and the safe builtins `printf -v`, a `printf` format with
   a `%n` conversion, and `test`/`[` with `-v` or `-R`. A `<subst>` or
   unquoted-glob argument that could expand to one of these counts too (for
   `printf`, only the first argument and the format after `--`).
9. **Apply unconditional denials.** Execution-hiding commands such as `eval`,
   `env`, and `sudo`, and bash builtins that assign or change later lookup or
   process state such as `read`, `hash`, `set`, and `export`, deny on the raw
   basename before resolution and cannot be re-allowed. Bash runs the builtin
   even when a trusted `/usr/bin` shim of the same name exists, and a quoted
   declaration builtin (`'export' PATH=x`) escapes step 8's syntax check but
   still runs the builtin. This fires before step 10
   so an unresolvable or untrusted spelling still denies.
10. **Resolve commands.** Safe builtins are accepted directly. Other commands
    must resolve through inherited `PATH` or from `cwd` to an executable in a
    trusted directory: the global `trust` directories plus, when the global
    `project-trust` gate is `under-cwd`, project-tier `trust` directories inside
    the project directory. If the command list contains `cd` anywhere — in any
    position, loop, conditional, or subshell — every relative path containing
    `/` denies, since the shell would resolve it against a directory other than
    `cwd`. A path with a `..` component or a leading `~` denies: the kernel
    follows a symlink before it applies `..`, and Bash expands `~`, so either
    may run another file than the one checked. A bare name goes through the
    `PATH` entries in order and denies at the first one that is not an absolute
    path or has a `..` component, unless an earlier entry provides the command.
    Bash looks up empty and relative entries from its current directory, which
    a `cd` in the same command moves, so the denial doesn't depend on whether a
    file is there.

    All commands are resolved before Bash runs the first one, so `cp payload
    bin/git && git status` could plant a program after the check, and so could a
    background process or a parallel tool call. Under `sandbox nono` and inside
    the sandbox, a bare name found in a trusted directory therefore denies if the
    agent can change an untrusted `PATH` entry before that directory. The hook has
    the agent's rights and tries it out: it creates a randomly named file in the
    entry and in every directory above it, at most once per directory and hook
    call, and removes it again. Where a symlink is on the way, the directories it
    leads through count too.

    | Result | Meaning |
    | --- | --- |
    | `EACCES`, `EPERM`, `EROFS` | not writable |
    | `ENOENT`, `ENOTDIR` | nothing there, so only the directories above count; a dangling symlink denies |
    | file created, or any other error | deny |

    Trusted entries, entries behind the one that provides the command, safe
    builtins, and names containing `/` don't trigger this check. The
    [residual risks](ARCHITECTURE.md#residual-risks) list its limits. The resolved
    absolute path is carried into step 11.
11. **Match rules.** The rule's command token is compared against the resolved
    path from step 10: a bare-name token matches by basename, an absolute token
    matches exactly. Global and project denies run first, then ask rules, then
    allows. A match yields `deny`, `ask`, or `allow`; no match yields `ask`. A
    rule's [reason text](RULES.md#reasons) plays no part in matching. A
    `STDIN`-marked rule only matches stdin-fed commands. When the result is
    `allow` and the command is stdin-fed, the outcome is downgraded to the
    `stdin` directive's value (`allow` by default).
12. **Contain writes.** Redirect targets must be literal, without an unquoted
    leading `~` or glob character, and stay below `cwd`, `$TMPDIR`, or `/tmp`;
    `/dev/null`, `/dev/stdout`, and `/dev/stderr` are also valid. `>& target`
    counts as a write unless the target is a file descriptor (`2>&1`, `>&-`).
    If the command list contains `cd`, all write redirects deny. Read redirects
    are unrestricted.
13. **Aggregate and report.** Per-command results become one hook result and log
    record.

The implementation is split across `src/policy.go`, `src/extract.go`,
`src/resolve.go`, `src/path_probe.go`, and `src/match.go`.

## Aggregation

Pipelines, lists, and substitutions may produce several commands. Each is
evaluated independently, then folded with this precedence:

> `deny` > explicit `ask` > unmatched > `allow` — the strongest result wins.

Thus one denied pipeline stage denies the complete Bash invocation. The two
middle levels both report `ask` on the wire and in the log; they differ only in
automode, where an invocation that is merely unmatched defers while one matched
by an explicit `ask` rule always asks.

The reported reason names every command that has the winning decision, in order
and separated by `; `: all denying commands for a `deny`, whether a rule or a
structural check denied them, and all commands that need confirmation for an
`ask` — e.g. `no rule matches: curl z; ask rule: ask rm ANY`. The operator
approving a multi-line chain, or the agent rewriting a denied one, thus sees each
culprit at once. Commands with a weaker decision are left out, and a denied write
redirect, or an expansion outside argv, is named only when no command denied.

A rule's own [reason text](RULES.md#reasons) follows the rule after ` — `. When
one command matches several deny rules (or several ask rules), the first is
named, and so is every further one that has a reason. Repeated entries appear
once, and so does a reason text that several rules share: after its first
appearance only the rule is named.

## Logging

Hook mode appends one object per invocation to
`$HOME/.shizo/logs/YYYY-MM-DD.jsonl`:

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

A command's `rule` is the matched rule without its reason text, which `reason`
holds. `cwd` is the command's working directory and `project_dir` the session's
project directory, which selects the project tier. Decisions can thus be grouped
per project, e.g. `jq 'select(.project_dir == "/path/to/project")'`. Either is
omitted when it is unknown. `ignored_directives` lists the project-tier lines
that had no effect, such as a `trust` line the gate or fence drops; it is
omitted when there are none or when the policy failed to load. `shizo test
--json` prints the same shape for the directories it evaluated against, with an
empty `session_id`.

The wrapper refuses to start if the log directory is not writable; the direct
entrypoints (`shizo hook codex`/`copilot`) run the same preflight in-process
before evaluating. Once policy has fixed a verdict, an individual append
failure does not alter it.
