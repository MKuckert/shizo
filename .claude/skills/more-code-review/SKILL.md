---
name: more-code-review
description: "Extends and supersedes the code-review skill with a Security and a Comments axis: runs Standards, Spec, an OWASP Top 10:2025-based Security review, and a no-comments audit of the changes since a fixed point in parallel sub-agents and reports them side by side. Use whenever the code-review skill would apply — reviewing a branch, PR, diff, work-in-progress changes, or \"review since X\" — and prefer it over code-review (it loads code-review itself). Also use when the user wants a security review. To only strip or audit comments, use no-comments."
---

Four-axis review of the changes since a fixed point. It builds on the `code-review` skill, which owns the **Standards** and **Spec** axes, and adds:

- **Security**: does the change introduce an exploitable weakness, judged against the OWASP Top 10:2025?
- **Comments**: does the change add comments that should be deleted, or code that needs one to be understood? The [`no-comments`](../no-comments/SKILL.md) skill and its `comment-sicko` subagent own the rules.

## Process

### 1. Load `code-review`

Read the `code-review` skill's `SKILL.md` (path from your skill list; otherwise look under `~/.agents/skills/code-review/`, `~/.claude/skills/code-review/`, `.agents/skills/code-review/`). If it isn't installed, stop and point the user to Matt Pocock's skill: [`mattpocock/skills` → `code-review`](https://github.com/mattpocock/skills/tree/main/skills/engineering/code-review), installable via `npx skills add https://github.com/mattpocock/skills`.

`code-review` is the single source of truth for its steps. Everything below hooks into them; where this skill says nothing, follow `code-review` as written.

### 2. Run `code-review` steps 1–3

Pin the fixed point, identify the spec source, identify the standards sources, exactly as `code-review` describes.

### 3. Gather the security context

Collect what the Security sub-agent needs to judge exploitability. Done when every item below is either found (path noted) or confirmed absent:

- **Security docs**: `SECURITY.md`, threat models, security-related ADRs, auth/permission docs.
- **Trust boundaries**: where untrusted input enters the changed code (HTTP handlers, CLI args, queue consumers, file uploads, webhooks, LLM output).
- **Stack protections**: frameworks and libraries in play whose defaults already cover a category (ORM parameterisation, template auto-escaping, CSRF middleware), so findings aren't raised against protections that exist.
- **Supply-chain surface**: dependency manifests, lockfiles, CI/CD and container files touched by the diff.
- **Security tooling**: SAST, dependency or secret scanners configured in the repo (their rules are skipped, like linted standards).

### 4. Spawn all four sub-agents in parallel

Issue the Standards and Spec sub-agent calls as `code-review` step 4 specifies, and the Security and Comments sub-agent calls in the **same** batch, in the foreground. Each starts with a fresh context.

**Security sub-agent prompt** should include:

- Both diff commands and the commit list.
- The security context from step 3.
- The path to [`references/owasp-top-10.md`](references/owasp-top-10.md) (absolute path), with the instruction to read it in full before reviewing.
- The brief: "Review the diff against every category in the checklist, and walk each one explicitly. Read code outside the diff wherever exploitability depends on it: trace untrusted input from its source to the sink. Report only weaknesses the diff introduces or makes reachable; list pre-existing ones you happen to see separately under 'Noticed, not introduced'. Per finding give: OWASP category, `file:line`, the quoted hunk, a concrete attack scenario (attacker, input, effect), severity (critical / high / medium / low), confidence (confirmed / likely / possible), and the fix. Skip what the repo's security tooling already catches. End with the categories you checked and found clean. Under 600 words."

**Comments sub-agent**: spawn `comment-sicko` as `no-comments` step 1 and its platform note describe. The prompt should include:

- Both diff commands as the scope, limited to comments the diff adds or changes.
- The brief: "Report only: do not edit, create, or delete any file, because other reviewers are reading this working tree. Instead of deleting a comment, list it as `file:line` with the quoted text and one line on why it dies. List `MUST KILL` flags and skips as usual. Under 400 words."

If the spec is missing, skip the Spec sub-agent as `code-review` says; the Security and Comments sub-agents always run.

### 5. Aggregate

Follow `code-review` step 5, with the headings `## Security` and `## Comments` after `## Standards` and `## Spec`. Order the Security findings by severity, then confidence. Keep the axes separate: a security finding stays under `## Security` even when it also breaks a standard or the spec.

Check the Comments report against the rejection criteria in `no-comments` step 2 before presenting it: drop findings that one of `comment-sicko`'s exceptions covers, misstated `MUST KILL` reasons, and its opening line. If the sub-agent edited files anyway, undo only its edits and say so. Under `## Comments`, list the deletions first, then the `MUST KILL` flags.

The review changes no code. When the user or the calling workflow wants the Comments findings fixed, continue with `no-comments` steps 3–6 on the accepted ones, and delete the accepted comments yourself.

End with the one-line summary from `code-review`, extended by the Security and Comments counts and the worst finding of each.

## Why separate axes

Security cuts across the other axes: code can follow every standard and implement the spec to the letter while still trusting input it shouldn't. Standards reviewers read for convention and Spec reviewers for intent; an attacker reads for the gap between them.

Comments get their own axis because the other reviewers read a comment as an explanation and move on. `comment-sicko` presumes it guilty, and treats code that needs one as the real finding.

A dedicated sub-agent holds each view without the others diluting it.
