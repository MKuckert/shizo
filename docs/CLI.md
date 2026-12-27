# Commands

`shizo help` lists all commands and `shizo help <command>` shows one in detail. Except
for `shizo hook`, these commands are for the operator and never decide a real tool call.

| Command | Purpose | Where |
| --- | --- | --- |
| [`test`](#test) | show the decision for a command without running it | anywhere |
| [`validate`](#validate) | check rule files for errors | anywhere |
| [`add`](#add) | build one project rule from a command | outside the sandbox |
| [`edit`](#edit) | change a tier and approve it | outside the sandbox |
| [`attest`](#attest) | approve a tier or show what changed | outside; `--diff` anywhere |
| [`selfcheck`](#selfcheck) | check that the sandbox protects shizo | inside the sandbox |
| [`install`](#install) | register shizo with a harness or install its skill | outside the sandbox |
| [`info`](#info) | print the paths in use | anywhere |
| [`docs`](#docs) | read this documentation | anywhere |
| [`hook`](#hook) | decide a tool call; run by the harness | inside the sandbox |

Unless noted otherwise, a command exits with 0 on success, 1 on failure, and 2 on wrong
usage.

## test

```sh
shizo test [--assume-sandboxed] [--cwd DIR] [--project-dir DIR] [--json] 'COMMAND'
echo 'git push' | shizo test            # command from stdin
shizo test --stdin-json < hook.json     # replay a hook call
```

`test` uses the installed rules and their attestations, but writes no log. It exits 2 on
a deny and 0 on allow or ask.

- `--assume-sandboxed` skips only the check for the sandbox. Without the flag, `test`
  shows that denial first, followed by what the rules alone would say.
- `--cwd` is the directory the command would run in.
- `--project-dir` is the project whose `.shizo` applies. It defaults to the
  `project_dir` in the hook JSON, then to `--cwd`. `test` ignores `CLAUDE_PROJECT_DIR`,
  so pass the flag when you replay a call that ran in a subdirectory.
- `--json` prints the [log format](EVALUATION.md#logging).

Outside the sandbox, `test` can't tell whether the agent could change a directory in
`PATH`, so it misses [that denial](RULES.md#command-resolution).

## validate

```sh
shizo validate                  # the global tier and ./.shizo
shizo validate FILE...          # files checked as a global tier
shizo validate --project FILE   # a file checked as a project tier
```

```console
$ shizo validate --project .shizo
.shizo:2: warning: duplicate rule (first seen on line 1): allow ls ANY
.shizo:3: warning: rule has no effect: "eval" is unconditionally denied: allow eval foo
.shizo:4: warning: project trust is ignored: the global project-trust gate is off: trust node_modules/.bin
0 error(s), 3 warning(s)
```

An error means that the hook would deny every command. Warnings point out rules that do
nothing, for example because a deny rule covers them, and trusted directories that are
missing or lead out of the project. A note such as `overrides global: deny npm ANY` names a
global rule that the project [overrides](RULES.md#project-overrides). Neither affects the exit code.

## add

```sh
shizo add [--allow | --ask | --deny] [--any | --has | --exact] "COMMAND"
```

`add` turns a command into one rule for the `.shizo` in the current directory. Quote the
command as a whole. A short menu asks which part of a chain the rule is for, what it
does, and how much it matches; the flags skip those questions.

```console
$ shizo add --allow --any "git stash list"
Match which prefix?
  > git stash list ANY   (still denied: git HAS --ext-diff; still denied: git…
    git stash ANY   (still denied: git HAS --ext-diff; still denied: git HAS -…
    git ANY   (any use of git; still denied: git push ANY; still denied: git r…

rule: allow git stash list ANY
note: still denied: git HAS --ext-diff
note: still denied: git HAS --output
note: still denied: git HAS -c
…
after:
decision: allow
…
Write and attest this tier? [y/N] y
```

Up/Down or `j`/`k` moves, Enter selects, Esc or Ctrl-C cancels. Nothing is written until
you type `y`.

- `HAS` isn't offered for `allow`, because it ignores all other arguments:
  `allow pnpm exec HAS --reporter` would also allow `pnpm exec rm -rf . --reporter=x`.
- For a flag with a value, such as `--reporter=line`, you choose between any value and
  this one. For a bundle such as `-rf`, you can pick single letters, since `HAS -rf`
  misses `-r -f`.
- A program given by its path gets a rule with its absolute path.
- A note `overrides global: …` marks a rule that lifts a
  [stricter global one](RULES.md#project-overrides).
- Rules that would change nothing are left out. If none remains, or no rule can change
  the result, `add` says why and exits 1:

  ```console
  $ shizo add 'FOO=1 make'
  add: no rule can change this:
    make: assignment prefix or bare assignment is not allowed: make
  ```

`add` reads the rules as they are on disk, attested or not. Use `shizo edit` for the
global tier, `STDIN` rules, `ANY` in the middle of a rule, and commands with more than
100 arguments.

## edit

```sh
shizo edit [--global]                # open the tier in $EDITOR, then attest it
shizo edit [--global] --merge FILE   # merge drafted rules after you confirm the diff
```

Without `--global`, it changes the `.shizo` in the current directory.
[Attestation](ATTESTATION.md#merge-drafted-rules) describes the merge.

## attest

```sh
shizo attest --global                 # the global tier and the trusted part of PATH
shizo attest [FILE]                   # a project tier, by default ./.shizo
shizo attest --diff [--global | FILE] # what changed since the last approval
```

After attesting a project tier, it prints one line for each global rule that the project
overrides. See [Attestation](ATTESTATION.md).

## selfcheck

```sh
shizo selfcheck [--strict] [--workspace DIR] [--root DIR] [--json]
```

Checks by trying it that the agent can't write to shizo's files but can write logs. It
exits 1 if a check fails; `--strict` counts warnings about the workspace as failures. A
workspace path that can't be inspected is a warning too. See
[Sandbox](SANDBOX.md#check-it).

## install

```sh
shizo install claude-hook [--project | --local | --global]
shizo install pi-extension | opencode-plugin | claude-skill | agents-skill [--project | --global]
```

| Target | Project (default) | `--global` |
| --- | --- | --- |
| `claude-hook` | `.claude/settings.json` | `~/.claude/settings.json` |
| `pi-extension` | `.pi/extensions/shizo.ts` | `~/.pi/agent/extensions/shizo.ts` |
| `opencode-plugin` | `.opencode/plugins/shizo.js` | `~/.config/opencode/plugins/shizo.js` |
| `claude-skill` | `.claude/skills/shizo/SKILL.md` | `~/.claude/skills/shizo/SKILL.md` |
| `agents-skill` | `.agents/skills/shizo/SKILL.md` | `~/.agents/skills/shizo/SKILL.md` |

`claude-hook --local` writes `.claude/settings.local.json`. OpenCode's global path
follows `$XDG_CONFIG_HOME` if it is set.

Everything comes from the binary, so no source checkout is needed. Rerunning is safe:

- `claude-hook` adds its entry to the existing settings and refuses a file that isn't
  valid JSON.
- The other targets are copies that end in a checksum. An untouched copy is updated; a
  copy you edited, or a file from elsewhere, is refused. Remove it first.
- The hook, extension, and plugin call the `shizo.sh` next to the binary, which is
  created if it is missing. For Homebrew this is a path that survives upgrades.

## info

```console
$ shizo info
install-root	/home/me/.shizo
global-rules-path	/home/me/.shizo/global/rules
project-rules-path	/home/me/app/.shizo
attestation-dir	/home/me/.shizo/attestations
log-dir	/home/me/.shizo/logs
engine-dir	/home/me/.shizo/engine
hook-command	/home/me/.shizo/engine/shizo.sh
…
```

`--<key>` prints one value for use in scripts, as in
`rules=$(shizo info --global-rules-path)`. `--cwd DIR` selects another project. The two
`…-hash` entries let installed extensions notice that they are outdated.

## docs

```sh
shizo docs           # list the pages
shizo docs rules     # print one, through $PAGER on a terminal
```

## hook

```sh
shizo hook pretooluse | codex | copilot
```

Reads the harness's JSON from stdin and prints the decision in its format. Claude Code,
pi, and OpenCode call it through `shizo.sh`; see the page of your harness.

## Environment

| Variable | Effect |
| --- | --- |
| `SHIZO_DIR` | rules and attestations for operator commands, instead of `~/.shizo`. The hook ignores it and `HOME`, so the agent can't point it at other rules |
| `SHIZO_HOOK` | another wrapper for the pi extension and the OpenCode plugin |
| `SHIZO_DEBUG` | copies the raw hook input to `logs/stdin.log`, secrets included; leave it unset |
| `NO_COLOR` | turns off colors |
| `NONO_CAP_FILE` | set by `nono`; tells shizo that it runs in the sandbox |

Syntax highlighting for rule files is in [`conf/editor/`](../conf/editor). For VS Code,
link that directory to `~/.vscode/extensions/shizo` and reload the window.
