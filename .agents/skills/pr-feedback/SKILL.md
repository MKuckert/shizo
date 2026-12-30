---
name: pr-feedback
description: Fetches, triages, and addresses review feedback on a pull request (GitHub) or merge request (GitLab) created earlier (by the agent or by the user), from any reviewer — humans or bots. Use when the user says there is new feedback or review comments on a PR/MR that need to be worked on, or asks to address/fix the review on a PR/MR.
---

# Address review feedback on a PR

A PR was created earlier — either by the agent (in this or a previous session) or by the user — and reviewers have left feedback that must be addressed. Consider all feedback, regardless of who left it (humans or bots). "PR" below also means a GitLab merge request (MR). Work through the following flow.

## 0. Determine how to handle PRs

Before running any commands, decide which workflow to use, in this order:

1. **Project-specific workflow.** Look for project-specific instructions on how to access PRs, authenticate, fetch review feedback, and push (e.g. `AGENTS.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `README.md`, or docs and scripts they reference). If such a workflow exists, use it instead of the default commands below.
2. **Default CLI.** Otherwise, determine the host from `git remote get-url origin` and use the matching CLI: `gh` for GitHub, `glab` for GitLab (including self-hosted GitLab instances). Check that the CLI is installed and authenticated (`gh auth status` / `glab auth status`).
3. **Ask the user.** If neither applies — no project-specific workflow, an unknown host, or the CLI is missing or not authenticated — ask the user how to handle PRs in this project. Do not guess.

## 1. Locate the PR and repo

Resolve the target PR in this order, stopping as soon as it is unambiguous:

1. **Context.** If the PR is already clear from the current session — e.g. it was created in this session, was referenced in recent conversation, or the working directory plus branch match a known open PR — use it directly. Do not search.
2. **User input.** If the user named a repo/PR (e.g. `owner/repo#123`, `group/project!123`), use it.
3. **Search (only if the above is not clear).** Find the most recent open PRs by the relevant author:

  ```sh
  # GitHub
  gh search prs --author "@me" --state open --json repository,number,title,url
  # (per-repo alternative: gh pr list --repo owner/repo --author "@me")

  # GitLab (current project)
  glab mr list --author "$(glab api user --jq .username)"
  ```

  If multiple candidates exist, ask the user which PR.

4. **Checkout.** Confirm the local checkout of that repo exists and is on (or can be checked out to) the PR's head branch:

  ```sh
  # GitHub
  gh pr view <N> --repo owner/repo --json headRefName,headRepository
  git -C <checkout> fetch origin && git -C <checkout> checkout <headRefName>

  # GitLab (run inside the checkout)
  glab mr checkout <N>
  ```

## 2. Fetch the feedback

Fetch the review summaries, the inline code comments, and the conversation comments:

```sh
# GitHub: inline (per-line) review comments
gh api repos/owner/repo/pulls/<N>/comments \
  --paginate -q '.[] | {id, user: .user.login, path, line, diff_hunk, body}'

# GitHub: review summaries (overall assessment + status)
gh api repos/owner/repo/pulls/<N>/reviews \
  --paginate -q '.[] | {user: .user.login, state, body}'

# GitHub: conversation comments
gh pr view <N> --repo owner/repo --comments

# GitLab: all discussions (inline and general), unresolved only
glab mr view <N> --unresolved

# GitLab: raw discussions incl. file/line positions
glab api projects/:id/merge_requests/<N>/discussions --paginate
```

If there is no review feedback yet, tell the user and stop (do not fabricate feedback).

## 3. Triage

Build a worklist: one entry per comment with reviewer, file, line (in the PR diff), and the requested change. Categorize each:

- **must-fix** — bugs, correctness, security, failing checks
- **should-fix** — clarity, robustness, maintainability improvements
- **optional** — style nits or preferences

Decide which to apply. Apply must-fix and should-fix by default; apply optional ones unless they conflict with the project's existing conventions or the user's stated intent. If a comment looks wrong (the reviewer misread the code), **do not blindly comply** — note it as "disagreed, with reason" for the final report.

If the user asked to review the triage first (e.g. "show me before you change anything"), present the worklist with categories and planned actions, and wait for the user's confirmation before making any changes. Apply only what the user approved.

## 4. Implement the fixes

- Make the code changes in the local checkout, keeping them minimal and scoped to what the feedback asks.
- Run the project's build/tests (and `gofmt`/linters where applicable) before considering it done.
- If a fix is too large or ambiguous, implement what is clear and flag the rest for the user instead of guessing.

## 5. Commit and ask before pushing

- One logical commit (or a few well-scoped ones) with a message referencing the review feedback, e.g. `Address review feedback`.
- Do not push by default. After committing, ask the user whether to push the commits to the PR head branch.
- Only if the user confirms, push (using the project-specific workflow from step 0, if any):

  ```sh
  git push origin <headRefName>
  ```

- Do not force-push; the PR updates automatically.

## 6. Answer the review feedback in the PR

Reply to each review comment directly in the PR, in the thread where it was left: what was changed (with the commit SHA), or why the comment was disagreed with or deferred.

- **Only reply after the changes are pushed.** Replies refer to changes, so reviewers must be able to see them. If the user chose not to push, do not post any replies yet. Tell the user that the replies will be posted after the changes are pushed, and post them once the push has happened (e.g. when the user asks the agent to push later).
- If there are no changes to push (e.g. every comment was disagreed with), reply right away.
- Use the project-specific workflow from step 0, if any. Otherwise:

  ```sh
  # GitHub: reply in the thread of an inline review comment
  gh api repos/owner/repo/pulls/<N>/comments/<comment-id>/replies -f body='<reply>'

  # GitHub: reply to a review summary or conversation comment (no threads; mention the reviewer)
  gh pr comment <N> --repo owner/repo --body '<reply>'

  # GitLab: reply in a discussion thread (inline or general)
  glab api -X POST projects/:id/merge_requests/<N>/discussions/<discussion-id>/notes -f body='<reply>'
  ```

## 7. Report back

Give the user a compact summary:

- PR link
- Per comment: **addressed** (what changed) / **disagreed** (why) / **deferred** (why, e.g. ambiguous or out of scope)
- Test/build status
- Push status: pushed, or committed locally only (not pushed)
- Reply status: replies posted, or pending until the changes are pushed

Do not edit reviewers' comments on GitHub/GitLab unless the user asks. Note that reviewers may leave new feedback after a push — if new feedback arrives, the user can trigger this skill again.

Finally, check whether the `standards-from-review` skill is installed: it is in your available skills, or a `standards-from-review/SKILL.md` exists in a skill directory (e.g. `.agents/skills/`, `~/.agents/skills/`, `.claude/skills/`, `~/.claude/skills/`). It is user-invoked, so it may not appear in your skill list. If it exists, end the report with one line telling the user they can run it next to distill new coding standards from this feedback round. If it does not exist, say nothing about it.
