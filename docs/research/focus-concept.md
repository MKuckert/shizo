# focus: directing human review to the changes that matter

**Date:** 2026-12-22. **Status:** concept, nothing decided.
**Starting point:** the risk-area map and detector in
[PR #51](https://github.com/MKuckert/shizo/pull/51).

## Recommendation

Don't build a product yet. Run a small pilot on one or two projects that are not
written in Go, using a stripped-down version of the existing detector that maps
files only. Run [Review Map](https://github.com/yuvraj-ships/reviewmap), the
closest existing tool, on the same pull requests. Build further only if the
pilot passes the tests under [How we would know](#how-we-would-know-it-works).

- **The idea is sound, but no longer rare.** Several small open-source tools
  already mark risky lines in a pull request, and at least two let a team
  declare critical paths.
- **The valuable part is the map, not the software.** A short list, owned by the
  team, of what must not break and what to check there. Any tool could read it.
- **The main claim is untested.** We know focus shortens the reading list. We
  don't know that reviewers then find more, or that the skipped part is safe.

## 1. Problem and scope

AI raises the number of changed lines, while the time people have for review
stays the same. The likely result is even, shallow reading, where a critical
line gets the same glance as a test fixture.

**For:** teams that merge many AI-written changes and can name what must not
break. A team that can't name it needs that conversation first, not a tool.

**focus is not:**

- a bug finder. It says where to look, not what is wrong;
- an approval or a gate. CODEOWNERS and approval policies do that;
- a statement that the rest is safe. Unmarked code still needs tests and
  automated review. Reading it less is a risk the team accepts knowingly.

## 2. What the first version shows

I ran today's map over 20 earlier pull requests of this repository, 9,310
changed lines. PR #19 is left out because it is mostly vendored text.

| What a person reads closely | Share of changed lines |
| --- | --- |
| Everything except tests and Markdown | 41% |
| Mapped files, counted whole | 29% |
| Mapped files and Go symbols (current tool) | 20% |

1. **Much of the saving needs no map.** Leaving out tests and Markdown already
   removes 59%.
2. **Symbols help less than expected.** They take the share from 29% to 20%, and
   five of the 20 pull requests account for almost all of that. A first version
   for other languages can do without them.
3. **The map already has a hole.** PR #48 added `src/boundary.go`, a new check
   that decides denials. No entry covers it. The report would name the file only
   in its list of files outside the areas.
4. **Looking in the right place is not enough.** PR #33 changed only mapped code
   under `src/` and was corrected several times after review. The redirect check
   it added still had the gap later reported as #44.

These figures come from one small, security-focused repository, and today's map
was applied to older code. All six issues labelled `bug` were fixed in mapped
code, but that proves nothing: the map was written after they were known.

## 3. The map: who writes it and how it stays true

**The team owns it.** AI drafts, a person confirms. An entry needs one sentence
that only the team can vouch for: what breaks if this is wrong, and what to check.

**First map.** AI reads the architecture docs, past fixes and CODEOWNERS, then
proposes at most ten areas. A person who knows the system accepts, edits or
rejects each one. Until then the report calls the map a draft. This step may be
the real bottleneck: the map for this repository is still unconfirmed.

**Keeping it current.** Three triggers, each at a moment when someone is already
looking at the code:

- An entry matches nothing any more: the check fails (exists today).
- A new source file appears beside mapped ones: the report asks whether it belongs.
- A bug is fixed outside the map: the report asks whether the place should be added.

AI may propose additions at any time. Removals always need a person, and the base
branch's map keeps applying until the change is merged.

## 4. Risky changes outside the map

Marking everything suspicious would bring back the original problem. So these
hints appear in their own section, clearly separate from the map, at most three
per pull request:

1. **New file beside mapped files.** In the 20 pull requests, this would have
   asked about seven files in five of them, including `boundary.go`. That is
   tolerable, and most answers would be "no".
2. **Tests that lost lines** (exists for Go; needs a file pattern elsewhere).
3. **AI suggestions, with a reason.** Optional and later. They can add places to
   look, never remove any, because text in the pull request can steer a model.

Races, performance and risk spread over many small edits have no fixed location.
A map can't catch them. focus should say so and leave them to tests and automated
review.

## 5. Smallest useful version

One standalone program that reads a map and a Git diff and writes the report and
the viewer. Compared with today's tool:

- **Drop** Go symbols at first. Existing symbol entries can keep working in Go.
- **Add** a configurable pattern for test files, a `check` command for dead
  entries (today a Go test in this repository), and the new-file hint.
- **Separate** links, comment and annotations from the core, so each platform is
  a thin layer.

**Languages:** any, because only files are mapped. Add Tree-sitter only if a
pilot project has large files that are partly critical and splitting them is not
an option.

**Platform:** GitHub first, because the workflow already runs there. If the pilot
projects are on GitLab, that order flips, and the case for an own tool gets
stronger: Review Map's command line reads any diff, but there it ignores the
checklists and takes its configuration from the checked-out branch, so a merge
request could loosen its own review. How a GitLab job may post comments is not
checked yet.

## 6. How we would know it works

The obvious measure, "were later bugs inside a mapped area?", rewards mapping
everything. It only means something next to the share of code that is marked.

**Before the pilot: test on history.** Take the code as it was some months ago
and draft a map using only what was known then. Then compare where later fixes
landed. This is cheap and needs no reviewers.

**During the pilot,** for each project:

| Question | Continue if |
| --- | --- |
| Does the map find the risky places? | It covers at least twice as many later fixes as its share of the code would by chance |
| Is it better than no map? | It beats the most frequently changed files at the same share |
| Is it short enough? | Median pull request at or below 30% marked |
| Does it change reviews? | Reviewers use it unprompted and raise real problems in marked code |
| Does the map survive? | Hints get an answer, and someone other than its author has edited it |

The thresholds are proposals. Bugs are rare, so one project will not give a firm
answer on the first two. Review comments are a weak substitute: a 2026 study of
330,000 pull requests reports that files with more comments were not less likely
to need later fixes [1].

**Stop if** the history test fails, or if Review Map serves the pilot equally well.

## 7. Existing tools, and whether to build

| Tool | Team defines critical code | Marks places inside the change | Gap compared with focus |
| --- | --- | --- | --- |
| [Review Map](https://github.com/yuvraj-ships/reviewmap) | Yes: paths with a level and a checklist of what to check, read from the base branch | Whole files; single lines only for its general rules | No symbols, follows only the new path of a rename, comments only on GitHub |
| [diff-sommelier](https://github.com/rwrife/diff-sommelier) | Yes: path patterns with points and a reason | Yes, ranks hunks | Mixes the team's list with general heuristics; no critical symbols |
| [Claude Approvals](https://code.claude.com/docs/en/approvals-policy) | Yes: paths with a purpose, read from the default branch | Not described | Decides who must approve, not where to look. Paid plans, GitHub only |
| Copilot approvals [2] | Paths it may approve | Not found | Same |
| CodeRabbit Change Stack [2] | Path instructions for its AI | Groups changes, attaches findings | No team-owned list of critical code found |
| ARCTIC, "Code Critique" [3] | Not found | Yes, ranked regions | Research system, scored by a model |
| RADAR at Meta [4] | Not found | No, rates whole changes | Internal. Approves low-risk changes automatically |

Review Map and diff-sommelier are very young: one star and none, 34 and 25
commits. I ran Review Map over 22 pull requests of this repository and read its
source. Its releases from 1.17.0 on, including the `v1` tag, fail to load as a
GitHub Action, so [PR #52](https://github.com/MKuckert/shizo/pull/52) pins 1.16.0
to try it here. diff-sommelier I know only from its documentation.

**What is left for focus** is narrow: symbol precision, marking the critical lines
themselves, hints about unmapped files, and independence from platform and vendor. That justifies
a small tool. It does not yet justify a product.

| Option | For | Against |
| --- | --- | --- |
| **A. Pilot with the existing detector, files only** (recommended) | Little new code; tests the map itself | One more tool to look after |
| B. Adopt Review Map | Nothing to build; also has general risk rules | Unproven project; marks whole files |
| C. Contribute the missing parts to B | Shared upkeep | Depends on its maintainer; no GitLab |
| D. CODEOWNERS or an approval policy only | Built in, can block a merge | Points at people and files, not at lines |
| E. Let AI rank every change, no map | No upkeep; finds unmapped risk | Not repeatable, can be steered, and the team never states what matters |
| F. Full product with many languages and platforms | Widest reach | Crowded field, unproven benefit |

D works alongside A. If the map proves useful, it could also generate the path
lists and AI review instructions these tools expect, so a team maintains one list.

## 8. Decisions for the maintainer

1. **Pilot projects:** which one or two, and in which languages? This settles most
   other questions. Assumed: at least one not in Go.
2. **GitHub or GitLab first?** Assumed: GitHub.
3. **Open source or internal?** Assumed: open source, in its own repository, once
   the pilot succeeds.
4. **What happens to unmarked code?** May people skip it if tests and automated
   review pass, or must they still skim it? Assumed: skim.
5. **The map in PR #51:** are its ten areas right, and should `src/boundary.go`
   be added?

## Sources and confidence

**Checked directly:** the figures in section 2 (a copy of the detector run over
the pull requests, with the map from PR #51), Review Map's source and output, and
the documentation of diff-sommelier and Claude Approvals.

**From search summaries only,** because the originals were not reachable:

1. "Does Order Matter?", [arXiv 2609.22610](https://arxiv.org/abs/2609.22610)
2. [Copilot approvals](https://github.blog/changelog/2026-09-01-copilot-code-review-can-now-approve-pull-requests/)
   and [CodeRabbit Change Stack](https://docs.coderabbit.ai/pr-reviews/change-stack)
3. "From Code Review to Code Critique", [arXiv 2607.29516](https://arxiv.org/abs/2607.29516)
4. "Automating Low-Risk Code Review at Meta", [arXiv 2605.30208](https://arxiv.org/abs/2605.30208).
   Its low revert rate is partly by design, since it only approves changes already
   rated low-risk.

**Assumptions:** reviewers read marked code more carefully, teams will maintain a
short map, and reading the rest less costs little. The research I found doesn't
settle any of them. "Not found" in the table means a few searches turned up
nothing, not that the feature doesn't exist.
