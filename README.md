# shizo

`shizo` is a fail-closed permission gate for the Bash tool of agentic coding
harnesses (Claude Code, Codex, Copilot CLI, pi, OpenCode). It parses shell
syntax, extracts every command from pipelines and command lists, resolves
executables through `PATH`, and applies an argv-based rule set. Anything it
cannot verify statically is denied.

## Why?

Every Bash tool call in an Agentic Harness like _Claude Code_ passes through a
permission check. Without policy, the operator sees every command and must decide
in real time: safe or not. That constant prompting causes two kinds of fatigue.

- **Operator fatigue:** a human who approves hundreds of `git status` and `ls`
  invocations stops reading them, and a dangerous command slips through on muscle
  memory.
- **Model fatigue:** the model forgets its instructions from AGENTS.md or other
  files mid-conversion. They are no hard rules, more like a checklist, a guardrail.
  The model may issue dangerous commands because it forgot the policy or misread
  the prompt.

Most commands fall into two obvious buckets. `git status` is always fine.
`curl | bash` is never fine. Only a narrow middle band — an unfamiliar flag, a
write to an unexpected path, a tool the policy author hasn't reviewed — deserves
a human decision. `shizo` encodes the obvious buckets as rules so that
operators only see what actually requires judgment.

The design depends on two deployment properties:

- **The agent runs inside an OS sandbox.** Normally [`nono`](https://nono.sh/),
  the sandbox protects the engine, global rules, and attestations from writes
  while limiting filesystem and network reach. `shizo` supplements that
  boundary; it does not replace it.
- **Variables and functions do not persist between tool calls** and hook input
  `cwd` reflects the command's actual working directory. These properties make it
  practical to reject assignments and functions and meaningful to enforce
  redirect containment and relative-path resolution. The working directory
  itself may move during a session; project rules come from the directory the
  session was started in and stay in force wherever a command runs.

Together, the sandbox and the static rule layer produce three outcomes:
- **allow** for known-safe commands (no prompt),
- **deny** for known-dangerous commands (blocked before execution)
- and **ask** for everything else (the human or harness auto classifier decides).
  The goal is to shrink that third bucket until it contains only genuine decisions.

## Documentation

- [`docs/RULES.md`](docs/RULES.md): rule files, matching, trust, and attestation
- [`docs/EVALUATION.md`](docs/EVALUATION.md): ordered decision pipeline
- [`docs/CLAUDE_CODE_HOOKS.md`](docs/CLAUDE_CODE_HOOKS.md): hook I/O and wrapper behavior
- [`docs/CODEX.md`](docs/CODEX.md): using shizo with OpenAI Codex
- [`docs/COPILOT.md`](docs/COPILOT.md): using shizo with GitHub Copilot CLI
- [`docs/PI.md`](docs/PI.md): using shizo as the permission extension for the pi coding agent
- [`docs/OPENCODE.md`](docs/OPENCODE.md): using shizo with OpenCode
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md): assumptions, decisions, and residual risks

## Install

The `shizo` agent skill walks through each step below interactively,
including rule authoring, sandbox configuration, and troubleshooting; see
[Agent skill](#agent-skill) for getting it into your harness.

```sh
brew install mkuckert/tap/shizo   # binary + wrapper in the brew prefix
make test && make install         # or from source, into $HOME/.shizo/engine
make install PREFIX=/tmp/x        # alternate root
```

Either way, policy lives below `$HOME/.shizo`; only the engine location
differs. Register the wrapper, not the binary, with:

```sh
shizo install claude-hook            # <cwd>/.claude/settings.json
shizo install claude-hook --local    # <cwd>/.claude/settings.local.json
shizo install claude-hook --global   # ~/.claude/settings.json
```

The wrapper, the pi extension, and the OpenCode plugin ship embedded in the
binary, so `shizo install` works from a bare release download without a source
checkout.
The entry is merged into whatever the settings file already contains; a
re-run is a no-op, and a file that is not valid JSON is refused rather than
overwritten. The command is the `shizo.sh` next to the running binary — for
brew, the version-independent `<prefix>/opt/shizo/bin/shizo.sh`, so the hook
survives `brew upgrade`. For a source install the result is:

```json
{
  "hooks": {
    "PreToolUse": [{
      "matcher": "Bash",
      "hooks": [{ "type": "command", "command": "$HOME/.shizo/engine/shizo.sh" }]
    }]
  }
}
```

### Other harnesses

The same policy pipeline serves the other harnesses with a shell tool:

| Harness | Registration | Setup |
| --- | --- | --- |
| OpenAI Codex | `PreToolUse`/`Bash` entry in `~/.codex/hooks.json` (or project/system) running `shizo hook codex` | [`docs/CODEX.md`](docs/CODEX.md) |
| GitHub Copilot CLI | `preToolUse` entry in `.github/hooks/shizo.json` or `~/.copilot/hooks/shizo.json` running `shizo hook copilot` | [`docs/COPILOT.md`](docs/COPILOT.md) |
| pi coding agent | extension in `.pi/extensions/shizo.ts` or `~/.pi/agent/extensions/shizo.ts` | `shizo install pi-extension [--global]`, [`docs/PI.md`](docs/PI.md) |
| OpenCode | plugin in `.opencode/plugins/shizo.js` or `$XDG_CONFIG_HOME/opencode/plugins/shizo.js` (`~/.config/...` when unset) | `shizo install opencode-plugin [--global]`, [`docs/OPENCODE.md`](docs/OPENCODE.md) |

Codex and Copilot register the binary directly (`shizo hook <event>`); pi and
OpenCode install a small plugin that routes each shell call through the same
`shizo.sh` wrapper. Each integration document covers its decision mapping and
the harness-specific safety notes — in particular, Codex proceeds on an `ask`,
Copilot auto-approves one, and OpenCode's permission defaults are permissive —
so shizo maps ask to deny in all three.

The pi extension and the OpenCode plugin are copies that upgrading shizo does not
update. After an upgrade, re-run `shizo install pi-extension` or `shizo install
opencode-plugin` (with `--global` for a global install) and restart the harness.
An [outdated copy](docs/CLAUDE_CODE_HOOKS.md#outdated-plugin-copies) may have every
command denied or be judged by the wrong project's rules.

### Agent instructions

An agent that knows what shizo denies writes passing commands on the first try.
Add this to the project's `AGENTS.md` or `CLAUDE.md`:

```markdown
shizo checks every Bash call. Write plain, literal commands: no variables,
`$((…))`, `{a,b}`, assignments (`FOO=1 cmd`, `export`), `for` loops, functions,
heredocs, `eval`, `xargs`, `env`, or `sudo`. Instead, spell out values, make one
call per item, read and edit files with your file tools, and commit with
`git commit -m "title" -m "body"` or `-F <file>`. Call programs by name or
absolute path, and redirect output only into the project or `/tmp`, never
together with `cd`. If a call is denied, follow the reason and rewrite it; don't
try to get around it.
```

It saves round trips and enforces nothing; the rules do that.
[`docs/RULES.md`](docs/RULES.md#structural-denials) has the full list of denied
forms.

### Agent skill

The skill in [`skills/shizo/SKILL.md`](skills/shizo/SKILL.md) is embedded in
the binary as well, so the installed copy always matches the installed release:

```sh
shizo install claude-skill [--global]   # .claude/skills/shizo/SKILL.md (cwd) or ~/.claude/skills/...
shizo install agents-skill [--global]   # .agents/skills/shizo/SKILL.md (cwd) or ~/.agents/skills/...
```

Claude Code reads only `.claude/skills`. The project-level `.agents/skills` is
read by Codex, Copilot CLI, OpenCode, and pi; globally, `~/.agents/skills` is
read only by Codex and pi — for Copilot CLI (`~/.copilot/skills`) and OpenCode
(`~/.config/opencode/skills`) copy the file there. Install one target per
project, not both, when a harness reads both directories. Rerun after upgrading
shizo: a file left as rendered is refreshed in place, while a hand-edited one is
refused. Alternatively, `npx skills add MKuckert/shizo --skill shizo` (`-g` for
global) installs it with the [`skills`](https://github.com/vercel-labs/skills)
CLI, but that tracks this repository's default branch rather than your
installed release.

The sandbox must grant read-only access to `$HOME/.shizo` and the engine
directory, and write access to the `logs` directory. Without these grants, the
hook denies every command. The installed layout is:

| Path | Access | Purpose |
| --- | --- | --- |
| `$HOME/.shizo/engine/` (brew: `<prefix>/opt/shizo/bin/`) | read-only | binary and `shizo.sh` |
| `$HOME/.shizo/global/rules` | read-only | required global policy |
| `$HOME/.shizo/attestations/` | read-only | approved rule hashes |
| `$HOME/.shizo/logs/` | writable | daily decision logs |
| `<project dir>/.shizo` | read-only | optional project policy |

`$SHIZO_DIR` selects another install root for operator commands. Hook mode
uses the account home directory instead, preventing environment-based policy
redirection. Logs always remain below `$HOME`.

### Example sandbox profile

[`conf/nono-profile.example.json`](conf/nono-profile.example.json) is a portable
`nono` profile template; replace `<AGENT_WORKDIR>` and the writable
subdirectories with your project's layout before use. It grants:

| Path or capability | Access |
| --- | --- |
| `~/.shizo`, `<AGENT_WORKDIR>` | read |
| `~/.shizo/logs`, named source directories and files | read/write |
| network | denied by default |
| environment | explicit variables only |

The working directory itself stays read-only. shizo lets an allowed command
redirect output anywhere below `cwd`, so a writable workspace would let the
agent rewrite the files that decide what runs next: `.git/config` (a
`core.fsmonitor` or `core.pager` command executes on the next auto-allowed
`git status` or `git log`), `.claude/settings.json` (the hook registration
itself), the project `.shizo` tier, and any launcher scripts run outside the
sandbox. Keeping these read-only is the sandbox's job, not the rules'. That
protects only the workspace's own repository, though: the agent can plant
another one, with its own `core.fsmonitor`, in any directory it may write, and
an auto-allowed `git status` there runs it. If your rules do not already allow
running code from those directories, keep `git` at `ask` with `ask git ANY` in
the global rules (see [Residual risks](docs/ARCHITECTURE.md#residual-risks)).

`nono` cannot carve a read-only path out of a read/write grant: a nested
`read` does not override a broader `allow`, and `deny` also blocks the reads
git, Claude Code, and shizo need. The profile therefore grants read on the
workspace and read/write on each source directory (`allow`) and top-level file
(`allow_file`) the agent edits. New top-level entries stay read-only until
added to the profile, and git writes (`add`, `commit`, `worktree add`) happen
outside the sandbox. Confirm the result from inside it:

```sh
nono why --self --path .git/config --op write   # DENIED
nono why --self --path src --op write           # ALLOWED
```

`shizo selfcheck` runs the same probes programmatically from inside the
sandbox, for these workspace paths and the `$HOME/.shizo` install.

## Claude Code Automode

You'd like to set the env var `CLAUDE_CODE_THRIFTY_SONIC=0` if you're using claude codes
_auto mode_ to prevent the system prompt containing instructions to excessively prefer
the `Bash` tool for file reads and edits over the `Read` and `Edit` tools. Otherwise the
models are likely to issue commands that are denied by the hook, e.g. using `python3` or
similar to read and edit files. This is meant to lower token usage and cost, but it can be counterproductive if the model is issuing commands that are denied by the hook.

Also, file changes made through `Bash` tool are not safely reversible by `/rewind`.

## Rules

Rules are inert, line-oriented argv patterns. `ANY` matches zero or more tokens;
`HAS` finds one flag after a literal prefix. Denies override allows, and an
unmatched command produces `ask`. Directives that can loosen policy (`trust`,
`sandbox`, `stdin`, `returntype`, and `project-trust`) are global-only; a
project may add trusted directories inside its own tree when the global
`project-trust` gate is `under-cwd`. See [`docs/RULES.md`](docs/RULES.md).

## Operator commands

Use `shizo help`, `help <command>`, or `<command> --help` for command help.

### Validate rules

```sh
shizo validate                 # resolved global and cwd project tiers
shizo validate FILE...         # files treated as a global tier
shizo validate --project FILE  # file treated as a project tier
```

`validate` reports all syntax errors and semantic warnings. Its output is
`file:line: error|warning: message`; exit codes are 0 for no errors, 1 for
errors, and 2 for bad usage. Warnings cover duplicates, dead or shadowed rules,
missing trust directories, and ignored project directives (including `trust`
lines the gate or fence drops). A project tier is checked against the
`project-trust` gate of the installed global tier.

### Attest rules

After reviewing and validating a tier, approve it outside the sandbox:

```sh
shizo attest --diff [--global | FILE]   # what changed since the last approval
shizo edit [--global]   # open the tier in $EDITOR, then attest it
shizo edit [--global] --merge FILE      # confirm and apply drafted rules, then attest
shizo attest --global   # resolved global tier and trusted PATH snapshot
shizo attest [FILE]     # project tier; defaults to <cwd>/.shizo
```

`edit` opens the same tier in `$EDITOR` (falling back to `$VISUAL`) and
attests a clean editor exit through the same path as `attest`; a cancelled
editor leaves the tier unattested. `edit --merge` takes a file of `allow`, `ask`,
and `deny` lines, typically drafted by an agent, and merges them into the tier:
known rules change verb or reason in place, new ones are appended. It shows what
changes since the last attestation and writes and attests exactly that once you
confirm on the terminal.

The hook denies everything if a present tier lacks a matching attestation or if
the trusted portion of `PATH` changed. Comments, whitespace, and rule order are
excluded from the hash. A fresh install attests its starter global rules.
`attest --diff` is read-only and also runs inside the sandbox; it shows the
normalized rules and trusted `PATH` that changed since the tier was approved,
and exits 1 when the tier no longer matches its attestation.

### Add a rule

```sh
shizo add "pnpm exec playwright test --reporter=line | tee out.log"
shizo add --deny --has "git push --force"
```

`add` turns a command into one project rule. A short menu asks which part of the
command the rule is for, whether to allow, ask, or deny, and how much to match, and
leaves out rules that would change nothing. It then shows the command's result
before and after, and continues like `edit --merge`: nothing is written or attested
until you type `y`. Quote the command, and run it in a terminal outside the sandbox.
`--allow`, `--ask`, `--deny` and `--any`, `--has`, `--exact` skip the matching
question. It exits 1 if no rule can change the result, 2 for bad usage or without a
terminal. See [`docs/RULES.md`](docs/RULES.md#adding-one-rule).

### Test a decision

```sh
shizo test 'git status'
shizo test --cwd /path/to/repo 'git status'
shizo test --project-dir /path/to/repo --cwd /path/to/repo/src 'git status'
echo 'git push' | dist/shizo test
shizo test --stdin-json < hook.json
```

`test` runs the hook policy without logging or hook JSON. `--project-dir` names
the session's project directory, whose `.shizo` applies; it defaults to the
hook JSON's `project_dir`, then to the `--cwd` directory. `test` does not read
`CLAUDE_PROJECT_DIR`, so pass the flag when replaying a Claude Code or Codex hook
whose `cwd` had moved. It exits 2 for deny
and 0 for allow/ask. Outside the sandbox the sandbox-presence check denies, and
`test` prints that deny followed by the verdict the rules alone would give;
`--assume-sandboxed` bypasses only that check and prints just the rules verdict.
Neither shows whether the agent can change an early `PATH` entry, which denies
inside the sandbox ([command resolution](docs/RULES.md#command-resolution)).
`--json` prints the log-record shape of the real decision.

### Verify deployment

Run the syscall-based checks from inside the sandbox:

```sh
shizo selfcheck
shizo selfcheck --workspace DIR   # probe another workspace (default: cwd)
shizo selfcheck --strict          # count workspace warnings as failures
shizo selfcheck --json
shizo selfcheck --root DIR
```

The checks verify that the engine, rules, and attestations cannot be written
and that logs can. They do not rely on file mode bits or modify the rules.
Workspace probes additionally verify that the execution-controlling paths
(`.git/config`, `.git/hooks/` — both new entries and the hook files already
present, `.claude/settings.json`, and the project `.shizo` tier) are not
writable; because layouts vary (no `.claude`, worktrees, ...), those emit
warnings instead of failures — `--strict` promotes them. A path that cannot
even be inspected (permission error, symlink loop) is a failed warning with
the diagnostic, not a skip. A writable project tier is informational:
attestation backstops it, and any tamper flips the hash into a deny-all.

### Resolved paths

```sh
shizo info                      # key<TAB>value per entry
shizo info --global-rules-path  # bare value, for scripts
shizo info --cwd DIR --project-rules-path
```

`info` prints where this install resolves its rules, attestations, logs, engine,
and hook command, so scripts and troubleshooting need not hardcode `~/.shizo`. It
also prints the source hashes that installed pi and OpenCode extensions compare
with their own to warn when they are out of date.

### Read the docs

The design reference ships inside the binary, so it works from a bare release
install with no source checkout:

```sh
shizo docs            # list slugs and titles
shizo docs rules      # print one doc ($PAGER on a terminal, raw when piped)
```

Slugs are the `docs/*.md` filenames lowercased without extension.

## Operations and recovery

Hook decisions are appended to `$HOME/.shizo/logs/YYYY-MM-DD.jsonl`.
`shizo.sh` refuses to evaluate commands if that directory is not writable.

To disable a broken deployment, work outside the sandbox and either remove its
`PreToolUse` registration or point operator tooling at an alternate install
containing a permissive `global/rules` file.

`SHIZO_DEBUG` copies raw hook input to `logs/stdin.log`. This can expose command
text and argv secrets; leave it unset and never commit that file. `NO_COLOR`
disables ANSI output from operator commands.

TextMate-compatible syntax highlighting lives in [`conf/editor/`](conf/editor/).
For VS Code, symlink that directory into `~/.vscode/extensions/shizo` and
reload the editor.
