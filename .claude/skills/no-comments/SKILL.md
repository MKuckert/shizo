---
name: no-comments
description: "Spawn the comment-sicko subagent, fix accepted findings, and offer encodings for claimed constraints. Use when the user wants comments stripped or audited in a diff or files."
---

# No comments

Spawn comment-sicko. Act on accepted findings.

Defer to comment-sicko's fresh perspective.

**Platform note.** The subagent lives in [`.claude/agents/comment-sicko.md`](../../agents/comment-sicko.md), which only Claude Code loads. On another harness, spawn a general subagent that may edit files and tell it to read and follow that file.

## Scope

Use the caller's files or diff. Otherwise use the current diff against the base branch, default `main`, including the working tree.

## Steps

1. Spawn an `Agent` with `subagent_type: "comment-sicko"`. Pass the scope. Do not restate its rules.
2. Inspect its report and diff. Reject application-code edits, scope escapes, exception-protected deletions, misstated `MUST KILL` reasons, and flags that treat kept intentional code as guilty. Reshape flags on our-code surprises stay actionable. Do not restore those comments. A keep survives only with proof that one of comment-sicko's exceptions covers it. Audit missed scoped lint and TypeScript suppressions. Correctness or safety suppressions stay actionable `MUST KILL`s. Restore deletions only with exact exceptions and scoped proof. Before accepting thin `IMPORTANT` or `do not remove` kills or keeps, trace their symbol or its history in `git blame` and `git log`. If a kill is ambiguous, do not restore. If a keep is refuted or still ambiguous, delete it. Revert and rerun one rejected report with the failure named, undoing only comment-sicko's edits. Reject a second, report it open, and fail `/no-comments`.
3. Fix trivial accepted flags directly by deleting a dead path, dropping a parameter, or using the real API. If any fix needs a shape, sketch it once for the accepted set and surrounding code, using the **codebase-design** skill. Stop at the sketch. Step 4 implements.
4. Implement the smallest root-cause fix in scope. Remove every named workaround. If the root cause is out of scope, land the smallest in-scope fix and report the rest open. Never bolt on symptom guards. Fixes keep the gate fail-closed: a fix that could turn a deny or ask into an allow is reported open, not landed. Run `make test`.
5. Constraint comments say `do not remove`, `do not change wording`, or `talk to X before changing`. Leave keeps that comment-sicko's exceptions cover. Offer the cheapest in-scope type, runtime, test, or CI lint. Wait for interactive approval. Unattended runs require caller pre-approval. If approved, encode, delete, then run `make test` again. Otherwise delete, report the constraint open, and sketch out-of-scope work.
6. Report the deletion count, restored comments, reruns, design sketch, fixes, encoding offers, encodings, unenforced constraints, and other open work.
