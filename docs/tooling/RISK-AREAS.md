# Risk areas

Most changed lines in a pull request need less scrutiny than the few that
decide whether `shizo` still fails closed. `.github/risk-areas` maps those few,
and `tools/riskareas` shows which changes touch them. The report directs human
attention; it approves nothing and blocks nothing.

## The map

```
area attestation Proves an operator approved the rules. Check that no edit passes as approved.
file src/attest_verify.go
symbol src attestPath writeAttestRecord
```

- `area NAME WHY...` starts an area. The reason is shown to the reviewer, so it
  says what to check. Reports keep the order of the map: most critical first.
- `file GLOB...` maps whole files. `*` stays within a directory, and a trailing
  `/` covers everything below one.
- `symbol DIR NAME...` maps Go declarations of a package, for files that are only
  partly critical. A type includes its methods, `T.Method` names one, and globs
  work. Doc comments count, because they state the invariants.

Map a file when any new code in it would be critical, and symbols otherwise.
Keep the map small: once most changes are flagged, reviewers stop looking.

Symbols follow the code rather than line numbers. Both sides of the diff are
checked, so a deleted function is reported where it was, and one that moves
within its package also where it went. `make test` fails when an entry no longer
matches anything, so a rename has to update the map.

## Reading the result

Each pull request gets, from `.github/workflows/risk-areas.yml`:

- a comment, updated on every push, listing the touched areas with links to the
  lines;
- warnings beside the code in the Files changed tab, at most ten;
- a viewer, linked from the comment, with only the relevant hunks. Ticking a file
  as reviewed is remembered in the browser until that change itself is edited.

Pull requests from forks get no comment, because their token is read-only. The
report is then in the job summary.

Before pushing, `make risk` prints the report for the committed changes and
writes the viewer to `dist/risk-areas.html`. `BASE=REV` compares against
something other than `origin/main`.

## What it guarantees

A branch cannot hide a change by editing the map: the base branch's map always
applies, and the branch's can only add to it. CI runs the base branch's detector
and reads the branch as data. Go code that does not parse counts in full, and a
file marked binary is still diffed as text.

The limits:

- The map is a judgement. Critical code in an unmapped place is listed only by
  file name, under the files outside the areas.
- A pull request can edit the workflow itself, since GitHub runs the version from
  the pull request. Making `report` a required check exposes its removal.
- Go tests are not mapped. Test files that lost lines are named separately.
