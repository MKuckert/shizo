# Attestation

An attestation is your recorded approval of a rule file. A project's `.shizo` is in the
workspace, so an agent might be able to edit it. It gains nothing by that: under
`sandbox nono`, shizo compares every tier with its attestation on each command and
denies everything if they differ.

## Approve a change

Run these outside the sandbox. Without `--global` they work on the `.shizo` in the
current directory.

```sh
shizo edit [--global]                 # open in $EDITOR, then attest
shizo edit [--global] --merge FILE    # merge drafted rules, confirm, attest
shizo add "<command>"                 # build one project rule, confirm, attest
shizo attest [--global | FILE]        # attest the file as it is
shizo attest --diff [--global | FILE] # show what changed since the last approval
```

After you change a file by hand, or pull a change to it, look at the difference first:

```console
$ shizo test 'git status'
decision: deny
reason:   global rules changed since attestation — re-attest

$ shizo attest --diff --global
--- attested global tier (2026-12-25T11:27:32Z by me@laptop)
+++ current global tier /home/me/.shizo/global/rules
+ deny "git" "stash" ANY
attest: global rules changed since attestation — re-attest

$ shizo attest --global
```

`--diff` writes nothing, so it also works inside the sandbox. It exits 0 if the tier
matches, 1 if it doesn't, and 2 on an error.

`shizo edit` uses `$EDITOR`, then `$VISUAL`, and fails if neither is set. If the editor
exits with an error, the tier is not attested.

## Merge drafted rules

`shizo edit --merge` applies rules someone else wrote, typically an agent. The draft
holds complete `allow`, `ask`, and `deny` lines:

```console
$ cat /tmp/draft.rules
allow git add ANY
ask git push ANY

$ shizo edit --merge /tmp/draft.rules
0 error(s), 0 warning(s)

--- attested project tier (2026-12-25T11:28:21Z by me@laptop)
+++ merged project tier /home/me/app/.shizo
+ allow "git" "add" ANY
+ ask "git" "push" ANY

Write and attest this tier? [y/N] y
```

- A rule the tier already has, compared by its tokens and `STDIN`, changes in place. It
  gets the draft's verb and, if the draft has one, its reason. Other rules are appended.
- Nothing is removed. To remove or narrow a rule, use plain `shizo edit`.
- A directive or a malformed line rejects the whole draft. Comments aren't copied.
- The diff includes earlier edits that were never attested, because you approve the
  whole tier. Without a usable record, every rule shows as added.
- Only a typed `y` or `yes` on a terminal writes the tier. It writes exactly what was
  shown, even if the draft has changed since. If the tier itself has changed, or is a
  symlink, it writes nothing.

## What is covered

| Change | Needs a new attestation |
| --- | --- |
| comments, whitespace, rule order | no |
| any rule, reason, or global directive | yes |
| a project's `default deny`, or a `trust` line that takes effect | yes |
| a global rule that a project overrides, added, changed, or removed | yes, the project too; not for its reason alone |
| a project line that is ignored | no |
| `project-trust under-cwd` for a project that already has `trust` lines | yes |
| the trusted directories in `PATH`, or their order | yes, `--global` |
| programs in a trusted directory | not detected |

Each machine needs its own attestation for every project with a `.shizo`. A project
without one needs none.

## Overrides

If a project rule [overrides](RULES.md#project-overrides) a global one, the project's
attestation also names the global rule, without its reason:

```console
$ shizo attest --diff
--- attested project tier (2026-12-25T11:28:21Z by me@laptop)
+++ current project tier /home/me/app/.shizo
+ allow "npm" "test"
+ overrides deny "npm" ANY
attest: project rules changed since attestation — re-attest

$ shizo attest
attested project tier /home/me/app/.shizo -> /home/me/.shizo/attestations/….attest
overrides global: deny npm ANY
```

So a new global deny can't lose its effect in a project unnoticed: if a rule of that project
would override it, every command there is denied until you attest the project again. The same
happens if an overridden rule changes or goes away. Projects that override nothing keep
their attestation.

## How it works

`attest` parses the tier, drops comments and whitespace, sorts the rules, and stores the
SHA-256 hash of the result below `~/.shizo/attestations/`, together with a readable copy
for `--diff`. The global record also stores the trusted `PATH` entries in their order.
Project records store the project's trusted directories as absolute paths, and the global
rules it overrides.

On each command, the hook requires for every present tier a record with a known format
version and the same hash, the same trusted `PATH` entries, and an attestation directory
that the agent can't write to. Only the hash decides: `--diff` warns if the readable
copy doesn't match it or comes from an older format. `--diff` doesn't test whether the
directory is writable; `shizo selfcheck` does.

`sandbox dangerously-none` skips all of this. An agent without a sandbox could change
the records along with the rules.
