---
name: issue-graph
description: Shows open issues from the project's ticket tracker as a dependency tree built from their blocker relations, in the style of `git log --graph`, with milestone and labels. On first use, detects the tracker and builds a small helper program in an available toolchain. Use when asked for the issue/ticket graph, dependency tree, work order, or what blocks an issue — optionally filtered by milestone, label, or assignee, or focused on one issue.
---

# Issue graph

A small project-local helper program fetches the open issues and draws the graph. This skill only runs it and presents the output.

## Phase 0: Make sure the helper exists

Look for `.agents/issue-graph/config.md` in the project root.

- **Missing**, or its `Spec version` is lower than the one in [references/helper-spec.md](references/helper-spec.md): follow [references/initialize.md](references/initialize.md), then continue here.
- **Present**: use its tracker, access method, filter mapping, and run command for every call. Don't redo detection or ask the user again. If the run command fails because the helper is broken or the toolchain is gone, tell the user and offer to rerun the relevant steps of `initialize.md`.

## Run

Run the `Run` command from the config from the project root:

```sh
<run command> [--focus ID] [tracker filter flags]
```

Translate the user's request into flags using the `Filter mapping` table in the config, and rerun whenever they narrow or widen the filter. `--focus` shows one issue and everything blocking it; it combines with filters.

If the access method is MCP-only, fetch the issues through the MCP tools as described in the config's `Access` section and pipe them into the helper (`--stdin`) instead.

## Present

Show the output verbatim in a ```` ```text ```` block, followed by a one-line legend naming only the symbols that occur:

- An issue sits above the issues blocking it; its lines lead down to its blockers.
- `∙` has no open blockers and can start, `●` is blocked, `◉` is the focused issue.
- Milestone and labels are shown in the tracker's own notation (e.g. GitLab `%milestone ~label`); name the notation used.
- `⧗ ID`: an open blocker hidden by the filter.
- `↺ ID`: a cycle in the dependencies.

Comment on the order only when asked. For clickable issue references and dimmed milestone and labels, the user runs the run command themselves in a terminal, with `--color`.

Edges come from the dependency sources recorded in the config: native tracker relations and/or the description convention (`## Blocked by` / `Blocked by: ID` on the blocked issue, `## Blocks` / `Blocks: ID` on the blocking issue). Closed blockers don't count. A missing edge means no source states that blocker.
