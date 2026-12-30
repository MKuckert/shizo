# shizo

`shizo` is a fail-closed permission gate for the shell tool of coding agents: Claude
Code, Codex, Copilot CLI, pi, and OpenCode. It parses every command the agent wants to
run, finds the programs behind it, and checks each one against your rules. What it
cannot verify, it denies.

| The agent runs | shizo says | Why |
| --- | --- | --- |
| `git status -sb` | **allow** | matches `allow git status ANY` |
| `git commit -m "fix"` | **ask** | no rule matches, so you decide |
| `git status && git push` | **deny** | every command in a chain is checked; `deny git push ANY` wins |
| `git reset --ha''rd` | **deny** | rules see the argument Bash would pass: `--hard` |
| `eval "$CMD"` | **deny** | nobody can tell in advance what it runs |

These are real results with the [starter rules](conf/global-rules.starter).

## Why

Without a policy, you confirm every command yourself. After a hundred harmless
`git status` prompts, you stop reading, and the dangerous one slips through.
Instructions in `AGENTS.md` don't solve this: a model can forget or misread them.

Most commands don't need a decision. `git status` is always fine, `curl | sh` never is.
shizo turns both into rules, so you only see the commands that need your judgment.

## How it works

```text
Bash call ──▶ parse ──▶ resolve each program ──▶ match rules ──▶ allow / ask / deny
              │         │                        │
              │         │                        └ a deny wins; no match asks
              │         └ must be in a trusted directory
              └ variables, eval, heredocs, … deny
```

- **It checks commands, not text.** Pipes, chains, and substitutions are split up, and
  each command inside needs its own verdict. The strictest one decides.
- **It fails closed.** Broken rules, unapproved rule changes, a missing sandbox, or a
  crash deny every command.
- **It needs a sandbox.** shizo decides which commands start; an OS sandbox, normally
  [`nono`](https://nono.sh/), limits what they can touch and keeps the agent away from
  shizo itself. Neither replaces the other.

## Quick start

```sh
brew install mkuckert/tap/shizo   # then follow the setup steps brew prints
shizo install claude-hook         # register it for this project
```

Or build from source with Go 1.27: `make install` puts shizo and starter rules into
`~/.shizo`.

Try a command without running it:

```console
$ shizo test --assume-sandboxed 'git log --oneline | head -5'
decision: ask
reason:   no rule matches: head -5
commands:
  allow git log --oneline  (/usr/bin/git)  [allow git log ANY]
  ask   head -5  (/usr/bin/head)
```

If you want `head` to run without asking, add a rule for this project. A short menu
builds it, and nothing is written until you confirm:

```sh
shizo add --allow "head -5"
```

[Getting started](docs/GETTING_STARTED.md) covers the whole setup, including the
sandbox. Until that is in place, the starter rules deny every command.

## Rules

One rule per line, in `~/.shizo/global/rules` for all projects or in a project's
`.shizo`:

```text
allow git log ANY                 # git log with any arguments
allow make test                   # exactly this command
ask   git stash drop ANY          # always confirm, even if a broader allow exists
deny  git push ANY reason "ask the operator to push"
deny  STDIN python3 ANY           # python3 fed by a pipe or redirect
```

A deny beats an ask, and an ask beats an allow, whatever the order. A project can add
rules of its own. They [override](docs/RULES.md#project-overrides) a stricter global
rule only if they lie entirely within it and you have approved them. The [rules
reference](docs/RULES.md) has the syntax and tested recipes.

## Supported harnesses

| Harness | Set up with | When shizo says ask |
| --- | --- | --- |
| [Claude Code](docs/CLAUDE_CODE_HOOKS.md) | `shizo install claude-hook` | you are prompted |
| [pi](docs/PI.md) | `shizo install pi-extension` | you are prompted |
| [OpenCode](docs/OPENCODE.md) | `shizo install opencode-plugin` | denied |
| [Codex](docs/CODEX.md) | an entry in `hooks.json` | denied |
| [Copilot CLI](docs/COPILOT.md) | an entry in `hooks/*.json` | denied |

The last three can't be relied on to prompt after a hook asks, so shizo denies instead
of letting the command through.

## Terms

| Term | Meaning |
| --- | --- |
| **Harness** | the program that runs the agent and its shell tool, such as Claude Code |
| **Operator** | the human who owns the rules and answers prompts |
| **Tier** | one of the two rule files: global (required) or project (optional) |
| **Trusted directory** | a directory whose programs may run at all |
| **Attestation** | the operator's recorded approval of a tier's exact rules |

The [glossary](docs/GLOSSARY.md) has the rest.

## Documentation

All pages except those for contributors also ship in the binary: `shizo docs` lists
them, `shizo docs rules` prints one.

| Page | Read it to |
| --- | --- |
| [Getting started](docs/GETTING_STARTED.md) | install, register, and verify shizo |
| [Rules](docs/RULES.md) | write rules, with recipes |
| [Sandbox](docs/SANDBOX.md) | set up `nono` and check it |
| [Attestation](docs/ATTESTATION.md) | approve rule changes |
| [Commands](docs/CLI.md) | look up a `shizo` command |
| [Troubleshooting](docs/TROUBLESHOOTING.md) | find out why a command was denied |
| [Glossary](docs/GLOSSARY.md) | look up a term |
| [Evaluation](docs/EVALUATION.md) | see every step of a decision |
| [Architecture](docs/ARCHITECTURE.md) | understand the design and its residual risks |

## Limits

shizo reads commands, not programs. If your rules allow `python3 tool.py`, the script
can do anything the sandbox lets it. Rules can also miss a dangerous flag that nobody
listed. The [residual risks](docs/ARCHITECTURE.md#residual-risks) list what shizo does
not cover.

## Contributing

```sh
make check   # format, vet, complexity limit
make test    # needs a non-root user
make build   # dist/shizo
make site    # the website, into public/
```

CI runs the first three. To run them before every push, and to check commit messages,
turn on the git hooks:

```sh
git config core.hooksPath .githooks
```

Agent skills are declared in `apm.yml` and locked in `apm.lock.yaml`.
[`apm install`](https://microsoft.github.io/apm/) restores the locked versions,
`apm update` moves to newer ones.

[`AGENTS.md`](AGENTS.md) describes the code layout and conventions,
[`docs/tooling/CI.md`](docs/tooling/CI.md) the checks and releases, and
[`docs/tooling/WEBSITE.md`](docs/tooling/WEBSITE.md) the website. shizo is released
under the [MIT License](LICENSE). Adapted code is listed in
[THIRD-PARTY.md](THIRD-PARTY.md), changes in [CHANGELOG.md](CHANGELOG.md).
