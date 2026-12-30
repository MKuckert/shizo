# Agent Instructions

## What this is

`shizo` is a fail-closed gate for agentic harnesses' shell tools that
allowlists Bash commands at **subcommand granularity**. It parses each command
with `mvdan.cc/sh/v3/syntax`, splits pipes and `&&`/`||`/`;` chains, resolves
every command against the inherited `PATH` plus a configured trusted-dir set,
and matches argv tokens against a line-oriented rule DSL. Claude Code's
`PreToolUse` hook (matcher `Bash`) is the reference integration; Codex,
Copilot CLI, pi, and OpenCode attach through per-harness adapters (see Layout)
that share the same decision pipeline.

**Fail-closed is the core invariant:** anything that cannot be statically
verified is denied. When in doubt, deny — never widen behavior to make a case
"work." A deny wins over an allow, except where an attested project rule overrides
the global `deny` it lies within; an unmatched command yields `ask`, or `deny` if the
project says `default deny`.

The `docs/` folder is the authoritative design reference — `ARCHITECTURE.md`
(decisions, residual risks), `EVALUATION.md` (the ordered pipeline), `RULES.md`
(the DSL), `ATTESTATION.md` (approving rules), `CLAUDE_CODE_HOOKS.md` (the hook
I/O contract), and per-harness notes in `CODEX.md`, `COPILOT.md`, `PI.md`, and
`OPENCODE.md`. For operators, `GETTING_STARTED.md`, `SANDBOX.md`, `CLI.md`, and
`TROUBLESHOOTING.md` (denial reasons) sit beside them. `GLOSSARY.md` defines the
terms; use them in docs, reasons, and issues. Update the relevant doc when you
change the design, a command, or the text of a reason. The original design plan is archived
under `plans/`.

## Build, test, install

```sh
make check        # format, vet, and complexity limit — run before every commit
make test         # go test -count=1 ./... from the repo root  — run before every commit
make mutants FILES=src/gate   # bugs in a package or file that its tests would miss
make build        # -> dist/shizo
make install      # installs to $HOME/.shizo (never clobbers rules)
make install PREFIX=/tmp/x   # install elsewhere for verification
```

CI and the pre-push hook call `make check`, `make test`, and `make build`. When a command
changes, edit the `Makefile`, not the workflow.

`shizo help` prints a subcommand overview; `help <cmd>` (or `<cmd> --help`)
prints that command's usage. `shizo info` prints the paths this install
resolves — one `key<TAB>value` line per entry, or a single bare value with
`--<key>` (`rules=$(shizo info --global-rules-path)`). The operator docs
themselves ship inside the binary: `shizo docs` lists them, `shizo docs
<slug>` prints one.

Lint rule files before installing them:

```sh
dist/shizo validate                 # resolved global + project (cwd) tiers
dist/shizo validate FILE...         # explicit files, validated as a global tier
dist/shizo validate --project FILE  # validate FILE as a project tier
```

Dry-run a command through the pipeline (operator-only; never logs or emits hook JSON):

```sh
dist/shizo test --assume-sandboxed 'git status'   # command from args or stdin
dist/shizo test --cwd DIR --json 'git push'       # pick a project tier; log-line shape
dist/shizo test --project-dir P --cwd P/src 'git push'  # cwd apart from the project directory
dist/shizo test --stdin-json < hook.json          # replay a full hook JSON
```

`validate` is operator-only — it never touches the hook pipeline. It reports every
syntax error (not just the first, unlike the fail-closed loader) plus semantic
warnings (dead rules, missing trust dirs, shadowed allows, ignored project-tier
directives). Exit 0 = no errors (warnings allowed), 1 = errors, 2 = usage.

- Go 1.27. External deps: `mvdan.cc/sh/v3` parses commands, `golang.org/x/term`
  detects terminals and drives the menu of `shizo add`. Unix-only in practice.
- `make test` needs a non-root user. If `id -u` prints 0 (cloud containers), run it
  as described in `docs/agents/testing-as-root.md`; never accept the failures or
  skips that root causes.
- Tests are table-driven `_test.go` files next to each source file. Add cases
  there; every behavior change needs a test. A test that needs an install builds
  on `newFixture` (`fixture_test.go` in each package; shared set-up in `src/testenv`).
  Test decision code in `src/gate`, not through the CLI.

## Layout

The Go module root is the repo root; the hook ships from `src/` (Go, plus the
embedded `shizo.sh` wrapper, the `pi-shizo.ts` extension, and the
`opencode-shizo.js` plugin), and a single root file embeds the docs and the
agent skill.

`src/gate` is the package that decides; `src` is `package main` with the harness
adapters and the operator commands around it. `docs/ARCHITECTURE.md` "Packages" has
the dependency diagrams. Code that can change a decision belongs in `src/gate`, and
nothing there may depend on `src`.

In `src/gate/`:

| File            | Responsibility                                             |
| --------------- | ---------------------------------------------------------- |
| `policy.go` | `Decide()` — the §2 evaluation pipeline, aggregates outcomes; `BestCase()` — what rules could change about a command |
| `rules.go`      | load/parse global + project rules into a `Tier` each and merge them into a `Policy`; denies all on any load or attestation failure |
| `match.go` | `matchRule()` — pure argv-vs-rule token matching (`ANY`/`HAS`) |
| `override.go`   | pure comparison of two rules: which covers, overlaps, or is stricter, and which global rules a project rule lifts |
| `render.go` | pure: writes a rule back as a rule line, with the quoting it needs |
| `extract.go`    | argv extraction from the parsed AST; `<subst>`/`<var>` tokens |
| `boundary.go`   | pure checks that Bash ends backquotes, comments, and lines where the parser does |
| `resolve.go`    | command resolution: safe builtins, uncond-deny, PATH lookup |
| `path_probe.go` | finds `PATH` entries the agent can change, by creating a file in every directory that leads to them |
| `environ.go` | the environment the hook trusts: `PATH`, temp dirs, whether a sandbox is active |
| `attest_verify.go` | pure normalize/hash/compare helpers for rule attestation (no I/O) |
| `attest_record.go` | the hook's attestation check; writes/reads `.attest` records; the tier file `attest`, `add`, and `edit` work on |
| `paths.go` | install layout the rules depend on: rules, attestation store; `Within()` |
| `imports_test.go` | the only packages the gate may import |

In `src/`:

| File            | Responsibility                                             |
| --------------- | ---------------------------------------------------------- |
| `main.go`       | process entry; routes `shizo hook <event>` and the operator commands |
| `cli.go`        | operator side: help text, subcommand routing, and the flag parser all subcommands share |
| `paths.go`      | install layout that `gate` does not need: engine, logs     |
| `log.go`        | decision log records; written after the decision           |
| `harness.go`    | harness interface (Parse/Handles/Emit) + registry; shared `runHarness` driver; where the hook takes its paths from |
| `harness_claude.go` | Claude Code adapter — the reference envelope (`hook pretooluse`) |
| `harness_codex.go`  | Codex adapter — always exit 0, decision in JSON; ask maps to deny |
| `harness_copilot.go` | Copilot CLI adapter — dual payload format; ask maps to deny (#3590) |
| `validate.go`   | `shizo validate` — operator-only rule linter (all errors + semantic warnings) |
| `info.go`       | `shizo info` — operator-only; prints the install's resolved paths |
| `test.go`       | `shizo test` — operator dry-run of the evaluation pipeline |
| `install.go`    | `shizo install` — usage and the table of targets with their paths |
| `install_hook.go` | writes shizo.sh and registers it in Claude Code settings |
| `install_extension.go` | renders and installs the embedded pi/OpenCode extensions; never-clobber file helpers |
| `install_skill.go` | installs the embedded agent skill                       |
| `attest.go`     | `shizo attest` — operator-only CLI                         |
| `attest_diff.go` | `shizo attest --diff` — display of changes since attestation |
| `edit.go`       | `shizo edit` — operator-only; opens a tier in $EDITOR and attests it |
| `edit_merge.go` | I/O part of `edit --merge`: confirms the diff on the terminal, writes the tier, attests it |
| `merge.go`      | pure part of `edit --merge`: merges draft rules into a tier's text, pairs the diff |
| `add.go`        | `shizo add` — operator-only; asks for one rule for a command, previews it, hands it to the merge step |
| `add_rule.go`   | pure part of `add`: the rules that fit a command, and their quoting |
| `add_coverage.go` | pure part of `add`: which of them would change a decision |
| `menu.go`       | pure part of the arrow-key menu: keys, state, lines to draw |
| `menu_terminal.go` | I/O part of the menu: raw mode, reading keys, drawing    |
| `shizo.sh`       | wrapper installed as the hook `command`; fails closed; embedded in the binary for `shizo install claude-hook` and the pi/OpenCode plugins |
| `pi-shizo.ts`    | pi extension source; embedded in the binary for `shizo install pi-extension` |
| `opencode-shizo.js` | OpenCode plugin source (dual 1.x/2.x); embedded in the binary for `shizo install opencode-plugin` |
| `testenv/`      | temp dirs, `PATH`, and rule files for the tests of both packages |

Elsewhere:

| File            | Responsibility                                             |
| --------------- | ---------------------------------------------------------- |
| `docs.go`       | root-level embed of `docs/*.md` (served by `shizo docs`) and `skills/shizo/SKILL.md` (served by `shizo install claude-skill`/`agents-skill`) |
| `skills/shizo/SKILL.md` | the shizo agent skill; canonical location for `npx skills add MKuckert/shizo`; `.claude/skills/shizo` symlinks it so the repo dogfoods it |
| `tools/agentloop/` | gate of both agent loops, run on the host or in a cloud session: open-PR gate, issue pick, prompt-injection checks, tasks for idle runs, PR link, proposals, failure report (separate `main` package) |
| `tools/mutants/` | plants small bugs in a package and lists those its own tests miss; `make mutants` (separate `main` package) |
| `tools/agent-loop.sh` | host wrapper for one agent-loop run; `tools/` is read-only in the sandbox |
| `.focus.json` | code a human must review closely and what to check there; every file needs an area there or an entry in `src/focusmap_test.go`; every file in `src/gate` except tests must be `critical` (`docs/tooling/CI.md`) |
| `.reviewmap.json` | the same levels and checks for Review Map, which runs next to focus for a trial; change both together |
| `conf/`         | starter global rules, example Claude settings, editor grammar |

## Rules DSL (see `docs/RULES.md`)

- Directives (`returntype`, `trust`, `sandbox`, `project-trust`) are **global-tier only** and
  must precede any `allow`/`deny`. In a project file they are ignored and logged — except
  `trust`, which the global `project-trust under-cwd` gate honors, fenced to the project directory.
- `default deny` is **project-tier only** and must precede any rule. It turns the project's
  unmatched commands from `ask` into `deny`. In the global tier it is a load error.
- Project tier may add `deny` and `ask` rules, and its `allow` rules can turn an
  otherwise-unmatched (`ask`) command into `allow`. It lifts a global `deny` or `ask` only
  under `sandbox nono`, with a rule of a weaker verb that lies **entirely within** the global
  one (`allow npm test` within `deny npm ANY`); the attestation records each such override.
  Any other global `deny` wins. Loosening directives (`trust`/`sandbox`/`returntype`/`project-trust`) are global-only.
- `allow git status ANY` — `ANY` matches 0-n tokens (max one per rule).
- `deny git reset HAS --hard` — `HAS` matches one flag at any position.
- `deny git push ANY reason "ask the operator"` — `reason` ends a `deny`/`ask` rule and is shown
  with the decision; it never affects matching.
- A literal argument spelled `ANY`/`HAS`/`STDIN`/`reason` must be single-quoted.
- `sandbox` is **required** in the global tier (no default) — a missing directive
  denies everything. `sandbox nono` denies unless `NONO_CAP_FILE` is set;
  `sandbox dangerously-none` removes that gate — trusted environments only.

## Conventions & guardrails

- Documentation reads as one piece, not a changelog. When updating `docs/` or `README.md`,
  integrate new material into the existing narrative — rewrite surrounding
  sentences so the result reads as if it were always written that way. Never
  append "now mitigated" / "three historical vectors" / "as of v…" lists to
  existing prose; a reader who didn't see the diff should not be able to tell
  where old text ends and new text begins.
- Every example in `README.md`, `docs/`, and `site/` shows what shizo really does. Run it
  through `dist/shizo test --assume-sandboxed` before you write down its decision.
- Write no comments by default, in tests too. If code needs one to be understood, rename
  or restructure it. A comment may stay if it states a fact about Bash, a harness, or a
  dependency that the code cannot show, cites the `docs/` section that explains a
  constraint, or is read by a tool (`//go:embed`). `.claude/agents/comment-sicko.md`
  has the full list; comments in `conf/` are documentation for operators.
- Keep matching/extraction functions **pure** (no I/O) — that is what makes them
  testable. In `src/gate`, I/O lives in `rules.go`, `attest_record.go`, `resolve.go`,
  `path_probe.go`, `environ.go`, and `paths.go`.
- Never log or echo secrets. `SHIZO_DEBUG` mirrors raw hook JSON (attacker-
  controlled command text, argv secrets) to `logs/stdin.log` — keep it unset by
  default and never commit that file.
- `dist/` is gitignored; don't commit build artifacts.
- Don't loosen the uncond-deny set (`eval`, `exec`, `source`, `xargs`, `env`,
  `sudo`, …) or the safe-builtin allowlist without a corresponding `docs/ARCHITECTURE.md`
  update and tests.

## Language

- Write code artifacts (identifiers, comments, messages, file names) and commit messages in
  English, regardless of conversation language.
- For domain terms, use the English term from `docs/GLOSSARY.md`.

## Environment

- You run inside a `nono` sandbox with restricted file access, and `shizo` hooks into every
  `Bash` call. Don't assume you can read or write arbitrary files or directories.
- Prefer the builtin tools `Read`, `Edit`, `Grep`, `Glob` over `Bash` calls.
- Never create or enter git worktrees (`git worktree add`, `EnterWorktree`). The user
  creates them. To continue work in one: commit, name the branch, hand over to the user.

## Simplicity (Ponytail)

Applies to every task. Be lazy, not careless: read the task and the code it touches, trace
the flow end to end, then stop at the first rung that holds.

1. Speculative need: skip it and say so in one line.
2. Already in this codebase: reuse it. Look before you write.
3. Stdlib does it: use it. Between two equal options, take the one correct on edge cases.
4. The platform (OS, shell, harness) covers it: use it.
5. Installed dependency solves it: use it. Never add one for what a few lines can do.
6. One line is enough: write one line.
7. Otherwise: the minimum code that works.

- Fix bugs at the root cause: grep every caller first, then fix once where all callers route
  through.
- No unrequested abstractions, boilerplate, scaffolding "for later" or config for values that
  never change.
- Prefer deletion over addition, boring over clever, fewest files, shortest working diff in
  the right place.
- Name deliberate simplifications, with their ceiling and upgrade path, in the pull request,
  not in a comment.
- Never simplify away fail-closed behavior, input validation at trust boundaries, error
  handling that prevents data loss, security, or anything explicitly requested.
- Output: code first, then a brief report of what was skipped and when to add it. Give
  explanations the user asked for in full.

## Git

- Before implementing, run `git branch --show-current` and state the branch.
- On `main`, say so and wait for the user's confirmation before the first edit. Unattended
  agent loop runs create their branch instead, as their instructions say.
- Use [Conventional Commits](https://www.conventionalcommits.org/): `type(scope): summary`,
  scope optional, summary ≤ 72 chars. The release notes are grouped by type.
- Types: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `revert`, `ci`. Breaking changes:
  `!` or a `BREAKING CHANGE:` footer.
- AI commits MUST end with one trailer naming the exact model that did the work:
  `Co-Authored-By: <model name and version> <vendor noreply address>`. Do not add a second
  one if your harness already adds it. If you cannot tell your model, name the agent instead
  of guessing.
- No commits for pure conversation or abandoned experiments.
- Never force-push without clear permission.

## Definition of Done

- Acceptance criteria are met; tests are green locally and in CI.
- Contradictions with a decision in `docs/ARCHITECTURE.md` are raised in the pull request,
  never silently overridden.
- The pull request references the issue, if there is one.
- Significant changes (user-visible behavior, breaking changes, features, notable fixes) have
  one concise entry each under `## [Unreleased]` in `CHANGELOG.md`, linked to the commit or
  issue if notable. Skip typos, formatting and internal refactors.
- `CHANGELOG.md` follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). On release,
  entries move under `## [x.y] - YYYY-MM-DD`, newest first.

## Agent skills

Third-party skills are declared in `apm.yml` and listed in `apm.lock.yaml`. Never edit an
installed one: change it at its source, then run `apm update`. Where a skill calls
`code-review`, use `more-code-review`, which extends it.

### Issue tracker

Issues live in GitHub Issues on `MKuckert/shizo` (use the `gh` CLI). See `docs/agents/issue-tracker.md`.

### Triage labels

The five default triage labels, each named after its role (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

`docs/GLOSSARY.md` holds the terms, `docs/ARCHITECTURE.md` the decisions. Skills that expect `GLOSSARY.md` or `docs/adr/` at the root use these. See `docs/agents/domain.md`.

### Agent loop

`tools/agent-loop.sh` turns one approved `ready-for-agent` issue into one PR, unattended, on the maintainer's machine. Without one, it looks for an improvement itself. See `docs/agents/agent-loop.md`. If your prompt asks for a run of the cloud agent loop, follow `docs/agents/cloud-loop.md`; no other session needs it.
