# issue-graph config

Spec version: 1

## Tracker
GitHub Issues, repo `MKuckert/shizo` (from `docs/agents/issue-tracker.md`, referenced by `CLAUDE.md`).

## Access
Local CLI `gh` (own login; check with `gh auth status`). The helper calls
`gh issue list --state open --limit 100000 --json number,title,url,body,milestone,labels,blockedBy,blocking`
(gh paginates internally up to `--limit`). Needs gh ≥ 2.94 for the `blockedBy`/`blocking` fields.

## Dependencies
Both sources:
- Native GitHub issue dependencies (`blockedBy` / `blocking`) — the canonical form per `docs/agents/issue-tracker.md`.
- Description convention as fallback: `## Blocked by` / `Blocked by: #n` on the blocked issue, `## Blocks` / `Blocks: #n` on the blocking one.

## Notation
Issues `#n`. Milestone and labels in plain text, in brackets after the title:
`#4 title [milestone: MVP, bug, P1]`.

## Toolchain
Go 1.27 (standard library only), separate module in `.agents/issue-graph/src` so it stays out of the shizo module.

## Commands
- Build: none
- Test: `go -C .agents/issue-graph/src test ./...`
- Run: `go -C .agents/issue-graph/src run . [--focus N] [--color] [--stdin] [gh issue list filter flags]`

## Filter mapping
Filters are passed unchanged to `gh issue list` (state is always `open`).

| Request | Flags |
| --- | --- |
| milestone "MVP" only | `--milestone MVP` |
| a single label | `--label ready-for-agent` |
| all of several labels | `--label a --label b` (gh ANDs them) |
| any of several labels | `--search 'label:a,b'` |
| without a label | `--search '-label:wontfix'` |
| a cluster | `--label area:fail-closed` (also `area:rule-semantics`, `area:harness-feedback`, `area:operator-tooling`) |
| assigned to me / unassigned | `--assignee @me` / `--search no:assignee` |
| one issue and everything blocking it | `--focus 22` |
