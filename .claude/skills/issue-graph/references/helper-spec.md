# issue-graph helper spec

Spec version: 1

The helper fetches open issues, builds blocker edges, and prints a dependency graph in the style of `git log --graph`. [reference-implementation.go](reference-implementation.go) implements this spec for GitLab via `glab` (with integer IDs); [reference-implementation_test.go](reference-implementation_test.go) holds its tests. If this text and the reference disagree on rendering, follow the reference.

## Command line

```
<helper> [--focus ID] [--color] [--stdin] [tracker filter flags...]
```

- `--focus ID` (also `-focus`): show only that issue and its transitive open blockers. A leading `#` is stripped. Error if the issue is not in the filtered view.
- `--color` (also `-color`): force colour. Without it, colour is on only when stdout is a terminal and `NO_COLOR` is unset.
- `--stdin`: read issues as JSON from stdin instead of fetching (for MCP-only access).
- Everything else is passed unchanged to the tracker's list command or query as filters.

On error, print `issue-graph: <message>` to stderr and exit with status 1.

## Input

The helper needs two sets of open issues:

- **open**: all open issues, unfiltered. Used to decide whether a blocker is still open, and to collect `Blocks` relations.
- **shown**: open issues matching the filters. Equal to *open* when no filters are given.

Fetch every page; never stop at the first page.

Issue fields (the `--stdin` format is `{"open": [Issue...], "shown": [Issue...]}`, `shown` optional):

| Field | Type | Notes |
| --- | --- | --- |
| `id` | string | Tracker-native ID without prefix (`"4"`, `"ABC-4"`) |
| `title` | string | |
| `url` | string | Optional; used for hyperlinks |
| `milestone` | string | Optional |
| `labels` | string[] | Optional |
| `description` | string | Optional; parsed for the description convention |
| `blockedBy` | string[] | Optional; native "is blocked by" relations |
| `blocks` | string[] | Optional; native "blocks" relations |

Compare IDs in natural order (`ABC-2` before `ABC-10`, `2` before `10`).

## Edges

Collect, for every issue in *open* ∪ *shown*:

- Its `blockedBy` (native) and the IDs from its description's "blocked by" form → blockers of this issue.
- Its `blocks` (native) and the IDs from its description's "blocks" form → this issue is a blocker of each of them.

Use only the sources enabled in the config.

Description parsing works line by line (lines trimmed, case-insensitive):

- Heading `^#+\s*(blocked by|blocks)\s*:?\s*$` starts a section. Any other line starting with `#` ends it.
- Inside a section, a list item `^[-*]\s*<ref>` contributes its **first** reference only. Other lines (prose like `None (#8 is related)`) are ignored.
- Outside a section, a line `^[*_]*(blocked by|blocks)[*_]*\s*:[*_]*(.*)$` contributes **every** reference in the rest of the line. This matches `Blocks: #1, #2` and `**Blocks:** #1`.
- `<ref>` is the tracker's issue reference (`#(\d+)` for GitHub and GitLab, `([A-Z][A-Z0-9]+-\d+)` for Jira).

## View

1. Start with *shown*.
2. With `--focus`, keep only the focused issue and, transitively, its blockers that are in *shown* (breadth-first).
3. For each issue in the view, split its blockers, dropping self-references, duplicates, and blockers not in *open* (closed):
   - **parents**: blockers in the view, sorted.
   - **hidden**: open blockers outside the view, in discovery order.

## Order

Every issue comes before its parents. Use a depth-first walk with an explicit stack so chains stay together:

1. Count, for each issue, how many issues in the view it blocks (its dependents).
2. Roots are issues with no dependents and at least one parent. Isolated issues have neither. Push isolated issues first, then roots, each group sorted descending, so the smallest ID pops first and isolated issues come last.
3. Pop an issue and emit it. For each of its parents, decrement the dependents count; push those that reach zero (sorted descending).
4. Issues not emitted (cycles) follow at the end, in ascending order.

## Rendering

Keep a list of lanes; each lane holds the ID it waits for, or is free. For each issue in order:

1. Its column `c` is the lane waiting for it. If there is none, use the first free lane, or append a new one.
2. Lanes right of `c` that also wait for it **merge** into it and become free.
3. Parents later in the order are **drawn**. Earlier ones form a cycle and are shown as `↺ ID`. The first drawn parent takes over lane `c`. Each further one **branches** into the first free lane right of `c`, appending lanes as needed. With no drawn parents, `c` becomes free.
4. Draw two characters per lane: a symbol and a connector.
   - Symbol at `c`: `◉` if focused, `∙` if no parents and no hidden blockers, else `●`.
   - Other lanes, with `right` = the rightmost merging or branching lane (at least `c`):

     | Merge | Branch | `j == right` | Symbol |
     | --- | --- | --- | --- |
     | yes | yes | yes / no | `┤` / `┼` |
     | yes | no | yes / no | `╯` / `┴` |
     | no | yes | yes / no | `╮` / `┬` |

   - A lane that was busy before this row: `│`. A free lane between `c` and `right`: `─`. Otherwise a space.
   - Connector: `─` for lanes `c ≤ j < right`, else a space.
5. Trim trailing free lanes and trailing spaces of the row.
6. Text: `<ref> <title>`, then milestone and labels in the tracker's notation, then ` ⧗ <ref>` per hidden blocker, then ` ↺ <ref>` per cycle parent. GitLab notation: `%MVP`, `~bug`, quoted when the name contains whitespace (`%"Phase Team"`).
7. Pad all graph columns to the widest row (count characters, not bytes), then a space, then the text.

With colour: wrap the issue reference in an OSC 8 hyperlink (`ESC ]8;; URL ESC \ ref ESC ]8;; ESC \`) when a URL is known, and dim the milestone and labels (`ESC [2m … ESC [0m`).

## Golden tests

Port these and make them pass before first use (shown as GitLab-style integer IDs; adapt the reference syntax to the tracker).

Input A (open = 1, 2, 3, 5, 6, 7, 9):

| ID | Title | Milestone | Labels | Description |
| --- | --- | --- | --- | --- |
| 1 | top | Phase Team | ready-for-agent | `## Blocked by\n\n- #2 (why)\n- #3\n- #8 (closed)\n\n## Next\n- #9` (URL `https://example.test/1`) |
| 2 | middle | | | `## Blocked by\n\n- #3 (see #4)` |
| 3 | bottom | | | `## Blocked by\n\nNone (#1 is related)` |
| 5 | alone | | | `Blocked by: #6` |
| 7 | unrelated | | | |

No focus, no colour:

```text
●─╮ #1 top %"Phase Team" ~ready-for-agent
● │ #2 middle
∙─╯ #3 bottom
●   #5 alone ⧗ #6
∙   #7 unrelated
```

`--focus 2`:

```text
◉ #2 middle
∙ #3 bottom
```

`--focus 1 --color` (escapes shown as `\x1b`):

```text
◉─╮ \x1b]8;;https://example.test/1\x1b\\#1\x1b]8;;\x1b\\ top \x1b[2m%"Phase Team" ~ready-for-agent\x1b[0m
● │ #2 middle
∙─╯ #3 bottom
```

Input B, inverse direction (open = 1, 2, 3, 4):

| ID | Title | Description |
| --- | --- | --- |
| 1 | a | |
| 2 | b | `**Blocks:** #1` |
| 3 | c | `## Blocks\n\n- #1\n- #9 (closed)` |
| 4 | d | `Blocked by: #3\nBlocks: #1` |

```text
●─┬─╮ #1 a
∙ │ │ #2 b
  │ ● #4 d
  ∙─╯ #3 c
```
