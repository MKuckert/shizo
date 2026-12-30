# Initialize the issue-graph helper (Phase 0)

Run once per project, or again when `config.md` is missing, outdated, or the helper is broken. Work through the steps in order. Record every decision; step 7 saves all of them to the config.

## 1. Detect the ticket tracker

Stop at the first source that names the tracker unambiguously:

1. **Known project instructions.** What you already read from `AGENTS.md`, `CLAUDE.md`, or docs they point to (e.g. `docs/agents/issue-tracker.md`). Follow those pointers if you haven't read them yet.
2. **Repository hints.** `CONTRIBUTING.md`, `README.md`, `.github/ISSUE_TEMPLATE/`, `.gitlab/issue_templates/`, the host of `git remote get-url origin`, and Jira-style keys (`ABC-123`) in recent commit messages or branch names (`git log --oneline -n 50`, `git branch -a`).
3. **Ask the user.** If nothing is found or the hints conflict, ask which tracker the project uses and where (project, board, or instance URL).

Confirm the result with the user in one line before continuing, e.g. "Tracker: GitLab project `group/app` on `gitlab.example.com` (from `docs/agents/issue-tracker.md`). Correct?"

## 2. Decide how to access the issues

List the options that are available, check that each one works, and let the user pick:

| Access | Check |
| --- | --- |
| Local CLI (`gh`, `glab`, `jira`, `az boards`, …) | Is it installed? Is it authenticated (e.g. `gh auth status`, `glab auth status`)? Can it list one issue? |
| MCP server | Is a tracker tool available in this session? Can it list one issue? |
| HTTP API | Is the base URL known? Is the token in an environment variable? Can a read-only request list one issue? |

Prefer what the project instructions already prescribe. Otherwise prefer a CLI (the helper can call it directly), then the API, then MCP.

- **Credentials:** never write tokens into files. Record only the name of the environment variable or the CLI's own login.
- **MCP-only:** the helper can't call MCP tools. The agent fetches the issues through MCP, converts them to the helper's input format (see the spec), and pipes them into the helper with `--stdin`. Record the exact tool calls and field mapping.

## 3. Decide where dependencies come from

Inspect a few open issues and ask the user which sources count:

- **Native relations**, if the tracker has them: GitHub issue dependencies (blocked by / blocking), GitLab linked issues ("blocks" / "is blocked by"), Jira issue links ("blocks" / "is blocked by"), and similar.
- **Description convention**, on the blocked issue: a `## Blocked by` section (list items `- ID`) or a `Blocked by: ID, ID` line. On the blocking issue, the inverse: a `## Blocks` section or a `Blocks: ID, ID` line. Bold markers (`**Blocks:** #4`) are allowed.

Both may be enabled. If the project documents its convention (e.g. in `docs/agents/issue-tracker.md`), use that.

## 4. Map filters

Build a table that translates user requests into helper flags for this tracker. Start from the tracker CLI's or API's list filters (e.g. `glab issue list --help`, `gh issue list --help`) and cover at least:

| Request | Example (GitLab via `glab`) |
| --- | --- |
| milestone "MVP" only | `-m MVP` |
| a single label | `-l ready-for-agent` |
| any of several labels | one run per label if the tracker ANDs them (`-l a,b` means AND in `glab`) |
| without a label | `--not-label wontfix` |
| assigned to me / unassigned | `-a @me` / `-a @none` |
| one issue and everything blocking it | `--focus 4` |

Also note the tracker's notation for issue references, milestones, and labels (e.g. GitLab `#4 %MVP ~bug`, GitHub `#4` with labels and milestones in plain text, Jira `ABC-4`).

## 5. Pick a toolchain

Probe quickly what is available in this environment:

```sh
for c in go cargo node bun deno dotnet cc clang gcc python3 java ruby; do
  command -v "$c" >/dev/null 2>&1 && printf '%-8s %s\n' "$c" "$("$c" --version 2>&1 | head -n1)"
done
```

`dotnet` prints its version with `--version` as well; `java` may print it to stderr (captured above).

Present the available toolchains to the user with a short recommendation. Prefer one the project already uses. Otherwise prefer one that builds a single file with no dependencies (e.g. Go, a plain Node/Bun/Deno script, Python 3). The user decides.

## 6. Write and test the helper

Write the helper in `.agents/issue-graph/src/`, following [helper-spec.md](helper-spec.md). For the rendering algorithm, port [reference-implementation.go](reference-implementation.go) closely; it is the authoritative source for edge cases. Adapt only what differs:

- the fetch part (tracker, access method, pagination, native relations),
- issue IDs (strings, compared in natural order),
- the milestone and label notation,
- the flag names from the spec.

Use only the toolchain's standard library unless the user agrees otherwise. Port the golden test cases from the spec and run them. Don't use the helper until they pass. Then run it once against the real tracker and show the user the result.

## 7. Save the decisions

Write `.agents/issue-graph/config.md`:

```markdown
# issue-graph config

Spec version: <from helper-spec.md>

## Tracker
<tracker, project/instance, where this was found>

## Access
<CLI / API / MCP; auth check command; env var name for tokens; for MCP: tool calls and field mapping>

## Dependencies
<native relations and/or description convention, as decided>

## Notation
<issue, milestone, and label notation>

## Toolchain
<toolchain and version>

## Commands
- Build: <command, or "none">
- Test: <command>
- Run: <command, from the project root>

## Filter mapping
<table from step 4>
```

Then ask the user whether to add a pointer to the project's `AGENTS.md` (e.g. "Issue graph helper: `.agents/issue-graph/` — see `config.md`") and whether to commit `.agents/issue-graph/` (recommended). Build output (binaries) does not belong in the repository; add it to `.gitignore` if needed.
