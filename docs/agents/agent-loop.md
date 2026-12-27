# Agent loop

The agent loop works through the backlog without a human starting each step. A scheduler starts one run every 12 hours; a manual test run calls the same script, so it behaves exactly like a scheduled one. Each run turns one approved issue into one reviewed pull request. If no issue is eligible, an [idle run](#idle-runs) looks for one improvement itself. While a pull request waits for review, a run does nothing. Merging always stays with a human.

This loop runs on the maintainer's machine, inside nono. The [cloud agent loop](cloud-loop.md) does the same in Claude Code cloud sessions, with the same gate program, a different approval check, and weaker protection. Schedule only one of them.

## A run

`tools/agent-loop.sh` is the whole run. It holds a `flock` on the state directory, so runs never overlap (a tick that finds the lock held exits 0), and tees its output to `logs/<run id>.log` there.

```
agent-loop.sh                       host
  ├─ git clone main → $STATE/clone
  ├─ go build ./tools/agentloop     gate, built before the agent touches the clone
  ├─ agentloop pick                 open-PR gate, selection, prompt-injection checks
  │    ├─ open PR → exit 0
  │    └─ no eligible issue → task for an idle run
  ├─ shizo attest $CLONE/.shizo     approve main's project tier at the clone's path
  ├─ $CLONE/run_harness.sh -p "<prompt>"   nono, workdir = clone
  ├─ issue: agentloop link          find the agent's PR, append "Closes #n"
  │    └─ no PR or agent failed → agentloop fail
  ├─ idle: agentloop link           find the agent's PR, label it agent-idea
  │    or  agentloop propose        file the agent's proposal as an issue
  └─ rm -rf $STATE/clone
```

The split between host and sandbox is the point of the design. Everything that decides what the agent sees, or that runs git or `gh` with the user's rights, runs on the host; only the agent runs inside nono. The agent works in a fresh clone that is deleted after the run, never in the user's checkout and never in a worktree. It may write to `.git` in that clone, hooks and config included, so the host never runs git in the clone once the agent has started.

The gate (`tools/agentloop`, Go, standard library only) is built from `main` of that fresh clone before the agent runs, so the code that decides is always the reviewed and merged one. The user's own checkout is not used for this: interactive agent sessions can write to its `.git`. The sandbox profile keeps `tools/` read-only, so no agent session can rewrite the gate or the wrapper in place either. The gate reaches GitHub only through `gh api` and fails closed: any API error, or any answer it cannot read, means nothing is picked.

### Gate and selection

A run is a no-op while any non-draft pull request is open in `MKuckert/shizo`. One PR at a time keeps the loop from stacking work on unreviewed changes. Drafts are work in progress and don't hold the loop back, with one exception: a draft from one of the loop's own `agent/run-…` branches does, because its issue still carries `ready-for-agent` and would be picked again.

Otherwise `agentloop pick` lists the open issues labeled `ready-for-agent` and drops every one that:

- also carries `needs-triage`, `needs-info`, `ready-for-human` or `wontfix`;
- has an open blocker, either by GitHub's native issue dependencies or by the fallback convention in its approved body (a `Blocked by: #n` line or a `## Blocked by` list, see [issue-tracker.md](issue-tracker.md)), or whose dependency summary is missing;
- fails the prompt-injection checks below.

The rest are ordered `P1` first, then `area:fail-closed` before the other clusters, then oldest first. The first one is picked; one issue per run.

### Idle runs

If no PR gates the run and no issue passes the selection, `agentloop pick` returns a task of its own. Its kinds and their full text are in `tools/agentloop/idle.go`:

| Kind | Looks for | Delivers |
| --- | --- | --- |
| `faster` | one operation that can take less time, measured with a benchmark before and after | pull request |
| `memory` | one operation that can use less memory at run time, measured the same way | pull request |
| `simplify` | one small part that can be simpler, by a measure the PR names | pull request |
| `feature` | one new feature, extension, or adjustment | proposal |
| `remove` | one thing that costs more than it is worth | proposal |

The kinds that keep the behavior the same go straight to a pull request, in `src/gate` too. The others change what shizo is, so they need a decision before anyone writes code: the run files a **proposal**, an issue labeled `agent-idea` and `needs-triage`. The gate never applies `ready-for-agent`.

- **The clock chooses the kind**, not the agent: the kind changes every 12 hours and all of them take turns.
- **At most three proposals wait for triage.** While three open issues carry both labels, only the pull request kinds take turns.
- **Finding nothing is a good result.** The agent then delivers nothing, and the run ends with exit 0.
- **Nothing is suggested twice.** The task lists the titles of all open issues and PRs, and of the closed ones labeled `agent-idea`, so a rejected idea stays rejected. Only titles by authors on the labeler allowlist are listed, since nobody else's text may reach the agent.
- **The loop doesn't change its own rules.** The task excludes `.shizo`, `.sandbox/`, `.claude/`, `.github/`, `docs/agents/`, and `tools/`.

To accept a proposal, edit it as needed, remove `needs-triage`, and apply `ready-for-agent` last; a later run then implements it. To reject one, close it and keep `agent-idea` on it.

An open PR from an idle run holds back approved issues like any other. Merge or close it to let the loop go on.

### Prompt injection

An idle run takes its task from the gate alone. The only instructions any other run takes are the title and body of an issue that a trusted person approved by applying `ready-for-agent`.

- **Labeler allowlist.** The actor of the latest `labeled ready-for-agent` event must be on the labeler allowlist (`AGENT_LOOP_LABELERS`, default `MKuckert`). Who wrote the issue doesn't matter.
- **Pinned at labeling.** If the body was edited (GraphQL `Issue.lastEditedAt`) or the title changed (a `renamed` event) at or after that label event, the issue is skipped. Re-applying the label approves the current text. The text the agent gets is the one these checks approved: title, body and `lastEditedAt` come from one GraphQL snapshot, read between two reads of the event log, and an issue whose log grew in between (relabeled or renamed while being checked) is skipped for this run. The text from the issue listing is never used.
- **Nothing else is instructions.** The prompt carries only the title and body. The agent never learns the issue number: its branch is named after the run (`agent/run-<run id>`), and the host appends `Closes #n` to the PR body afterwards. The prompt tells it not to look the task up, nor to read comments, other issues or PRs.

Blast radius, outbound network and scope-checking in review are the same as for an interactive session.

### The agent

The prompt goes to `run_harness.sh` as an argument with `-p` first. Only then does the wrapper add `SANDBOX_COMMAND_DEFAULTS` (auto mode); with the prompt first, the session would be interactive and the run would hang. For a pull request, the prompt asks the agent to branch, implement the task following `AGENTS.md`, pass `make test`, review the branch with the `more-code-review` skill, whose subagents must not read GitHub issues or pull requests, and address its findings, then push and open a PR whose body follows the `pr` skill. If tests keep failing, the review leaves a blocking finding, or it cannot finish, it opens no PR. For a proposal, it asks the agent to push nothing and to end with the proposal as its final message. The sandbox profile caps the run at `CLAUDE_CODE_MAX_TURNS=1000` with `DISABLE_AUTO_COMPACT=1`.

### Result

After a run on an issue, `agentloop link` looks for an open PR from the run's branch and appends `Closes #n` to its body. The run succeeded only if the agent exited 0 and that PR exists. Otherwise, and also when a host step fails after the pick (attesting the clone's tier, say), `agentloop fail` removes `ready-for-agent`, adds `ready-for-human`, and comments on the issue with the outcome, the run id, and the agent's final message, which the prompt asks to be a short reason for stopping (quoted, capped at 3000 bytes). Nothing the agent posts this way reaches further than the PR it may open anyway. Removing `ready-for-human` and re-applying `ready-for-agent` puts the issue back in the pool. A PR the agent did open stays open for a human to judge, and keeps later runs gated until it is closed.

An idle run has no issue to report on, so its failures are only in the log. `agentloop link` without an issue number labels its PR `agent-idea`. For a proposal, `agentloop propose` takes the agent's final message: a line `Proposal: <title>`, then the text of the issue. Without such a line it files nothing. The host reads only that message and no file from the clone, where the agent could have planted a link to one of the host's files.

## Setup

The loop runs on the host that already runs interactive sandboxed sessions of this repo: `nono`, the harness named in `.sandbox/defaults.sh`, the shizo hook, `go`, `git`, `gh`, `jq` and `flock` (`brew install flock` on macOS) must all be installed. The host's `gh` makes every GitHub call of the gate and needs rights to comment, label and edit PRs on the repository; the wrapper checks `gh auth status` before anything else and stops if it fails. Under cron, where a keychain login may not be reachable, export `GH_TOKEN` from the config file instead. The sandbox profile does not pass `GH_TOKEN` on, so the agent never sees it; it pushes with its own read of `~/.config/gh`.

The agent runs under the same shizo attestation as an interactive session, which shapes two parts of a run. The global record pins the trusted directories of `PATH` in order, duplicates included, and `PATH` reaches the agent unchanged, so the wrapper must run with the `PATH` that `shizo attest --global` saw: it leaves an inherited `PATH` as it is, and under cron, which starts with a bare one, `AGENT_LOOP_PATH` has to carry that value. A mismatch denies every agent command and the run fails. Project records are keyed by the rules file's absolute path, so the clone's `.shizo` has none of its own; the wrapper attests it after the pick, before the agent starts. That file is `main`'s, merged by a human and read-only to the agent, so the attestation records an approval the merge already gave.

The order of `PATH` matters beyond the attestation: if it lists an untrusted directory that the agent can change, such as one in the clone, before the trusted ones, shizo denies every command behind it ([command resolution](../RULES.md#command-resolution)).

Optional configuration lives in `~/.config/shizo-agent-loop/config` (or `$AGENT_LOOP_CONFIG`), a Bash file the wrapper sources:

| Variable | Default | |
| --- | --- | --- |
| `AGENT_LOOP_REPO` | `MKuckert/shizo` | repository to work on |
| `AGENT_LOOP_REMOTE` | `https://github.com/$AGENT_LOOP_REPO.git` | clone URL |
| `AGENT_LOOP_LABELERS` | `MKuckert` | comma-separated logins allowed to approve issues |
| `AGENT_LOOP_STATE` | `~/.local/state/shizo-agent-loop` | clone, gate binary, lock, logs |
| `AGENT_LOOP_PATH` | inherited `PATH` | `PATH` for the run; must match the one the global tier was attested with (`echo "$PATH"` in that shell), with directories the agent can change behind the trusted ones |
| `AGENT_LOOP_SHIZO` | `~/.shizo/engine/shizo` | shizo binary that attests the clone's project tier |

### Git and PR permissions inside the sandbox

The agent pushes and opens the PR itself, from inside nono. The profile lets it write `.git` in its clone (for `git commit`) and read `~/.config/gh` (for `gh pr create`, and for `git push` when `~/.gitconfig-agents`, the profile's `GIT_CONFIG_GLOBAL`, uses `gh auth git-credential` as its credential helper). The starter global shizo rules still `deny git push ANY`, and `gh pr create` is unmatched there (`ask`, which auto mode does not answer), so the global tier has to allow both deliberately before the loop can finish a run. Keep that opening as narrow as the rules allow, and confirm the result with a manual run before turning the scheduler on.

### Manual run

```sh
tools/agent-loop.sh
```

Exit 0 means nothing to do, another run held the lock, a PR was opened, or an idle run ended without an error; exit 1 means the gate failed or the run failed (see the log). To dry-run the selection alone:

```sh
go build -o /tmp/agentloop ./tools/agentloop
/tmp/agentloop pick --repo MKuckert/shizo --labelers MKuckert   # JSON of the task; exit 3 = an open PR
```

### Scheduler

Once a manual run has opened a PR as expected, schedule the same script every 12 hours, for example with cron (`crontab -e`):

```
17 */12 * * * /path/to/shizo/tools/agent-loop.sh >/dev/null 2>&1
```

The log goes to the state directory either way. An Orca automation calling the same script works the same.

## Not covered

Closed-but-unmerged (rejected) PRs of issues get no special handling, and the loop does not run in CI.
