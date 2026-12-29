---
name: standards-from-review
description: Derives new and sharpened coding standards from a PR's review feedback, after pr-feedback ran, and updates docs/CODING_STANDARDS.md and the repo's style config.
disable-model-invocation: true
---

# Turn review feedback into standards

Review feedback on a PR is a set of **lessons**: each comment a reviewer had to write is a rule the repo's standards did not carry yet, or carried too vaguely. Distill them so the next review (human or reviewer agent) catches the same thing without being told, and so the implementation gets it right in the first place.

Two homes, split by kind of rule:

- **Style file**: the repo's tool-enforced configuration (linter, formatter, `.editorconfig`, type-checker settings, e.g. `eslint.config.js`, `ruff.toml`, `.stylelintrc`, `checkstyle.xml`, `.golangci.yml`). Home of every **mechanical** rule: a fixed syntactic pattern, a banned API, an import shape, naming, a file-location rule. A deterministic check beats a written rule.
- **`docs/CODING_STANDARDS.md`**: home of genuine **judgement calls** only (design, naming intent, error-handling strategy, cross-file consistency, anything no tool can check). If the repo keeps its standards elsewhere (`CODING_STANDARDS.md` at the root, `CONTRIBUTING.md`), use that file instead of creating a second one.

If the `writing-for-agents` skill is available, load it first: the standards file is a document a reviewer agent consumes.

## 1. Collect the feedback

Use the PR from the current session (typically handled by `pr-feedback` just before). If the PR is not clear from context, ask the user which PR. If the feedback is not in context, fetch it as `pr-feedback` does in its steps 0–2.

Build a list: one entry per comment with reviewer, file/hunk, the requested change, and its outcome (**addressed** / **disagreed** / **deferred**). Done when every review comment on the PR is on the list.

## 2. Distill lessons

Read the current standards file and style file in full. Then for each comment decide:

- **Drop** it if it was disagreed with, or is a one-off fix (a bug specific to this change, a typo, a spec misunderstanding). A lesson must generalize: it would apply to code not in this PR.
- **Merge** comments that express the same lesson into one.
- For each remaining lesson, compare it with what the standards and style file already say:
  - **New**: nothing covers it.
  - **Sharpen**: a rule exists but is vague, or buried, so the code still violated it.
  - **Replace/remove**: the feedback contradicts or supersedes an existing rule.
  - **Already enforced**: the style file already checks it; the finding is why the check did not fire (disabled, not run in CI, wrong scope).

Done when every comment is either dropped (with a reason) or mapped to a lesson.

## 3. Classify and draft

For each lesson, pick its home:

- **Mechanical → style file.** Draft the concrete config change: enable or tighten an existing rule of a tool the repo already uses. Prefer built-in rules over custom ones; a custom rule or a new tool needs explicit user approval.
- **Judgement call → standards file.** Draft the rule:
  - State the target behaviour positively ("Return early on invalid input"), with a one-line reason.
  - Add a short before/after example when the rule is not obvious, drawn from the PR.
  - Place it under the matching existing heading; sharpen or replace an existing rule in place rather than adding a near-duplicate.

## 4. Confirm with the user

Present the proposal as a table: lesson, source comment(s), home (style file / standards), kind (new / sharpen / replace / remove / fix check), and the drafted change. List dropped comments with their reason below it.

Wait for the user's confirmation; apply only what they approved.

## 5. Apply and verify

- Edit the standards file and the style file. Create `docs/CODING_STANDARDS.md` only if no standards file exists.
- Run the changed tools (linter/formatter/type-checker) over the whole repo. If a new or tightened rule flags existing code outside this PR, report the count and ask the user how to proceed: fix it now, downgrade the rule to a warning, or scope it. Never leave the repo's check command red without telling the user.
- Commit as one commit, e.g. `docs(standards): derive rules from review of #<N>`. Ask the user whether it goes onto the PR branch or a separate branch. Do not push without asking.

## 6. Report back

- Rules added, sharpened, replaced, or removed per file
- Dropped comments with reason
- Check status (tools run, violations found in existing code and how they were handled)
- Commit SHA and branch, push status
