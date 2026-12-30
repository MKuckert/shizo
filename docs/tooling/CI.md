# Continuous Integration

CI runs on GitHub Actions (`.github/workflows/ci.yml`): `make check`, `make test` and
`make build` on every pull request and push to `main`, the site deploy on `main`, and
a release on `v*` tags. Mutation testing runs weekly. `make check` covers formatting,
`go vet` and the complexity limit.

The hooks in `.githooks/` run the same three targets before a push and check that commit
messages follow Conventional Commits. They are off until you run
`git config core.hooksPath .githooks`. As root, `make test` fails, and so does the push.

Actions are pinned to commits, except focus. Dependabot proposes updates once a month in
one pull request. Like any open pull request that is not a draft, it pauses the
[agent loops](../agents/agent-loop.md) until it is merged or closed.

## Agent skills

`apm.yml` declares the skills from other repositories, and [APM](https://microsoft.github.io/apm/)
installs them into `.claude/skills` and `.agents/skills`. The `apm` job fails when
`apm.yml`, `apm.lock.yaml` and the installed files disagree, so an edited copy does not
pass. Skills written or adapted here are not in `apm.yml`: `finish-featurework`,
`more-code-review`, `no-comments`, `plan-backlog`, `ponytail` and `shizo`.

## Complexity limit

`make complexity` fails when a function outside the tests has a cognitive
complexity above the limit in the `Makefile`, measured by
[gocognit](https://github.com/uudashr/gocognit). The number grows with every
branch, and faster when branches are nested. The limit is that of the worst
function today, so new code cannot get worse. Lower it when that function gets
simpler, and split a function rather than raise it.

## Mutation testing

`make mutants` shows what the tests would not notice. It plants small bugs in
`src/gate` and `src`, one at a time: a condition that is always true or always false,
or a statement that is missing. Then it runs the tests that reach the spot. The list it
prints names every bug that no test failed on. The sources stay as they are, because
the bugs exist only in the compiled test binary (`tools/mutants`).

Each package is measured by its own tests alone. A bug in `src/gate` that only a CLI
test in `src` would catch is therefore listed as missed: the gate has to be tested where
it is.

`.github/workflows/mutants.yml` runs it every week and on demand, with one job per
package, and puts the lists in the job summaries. It never fails because of a missed
bug: some change nothing that matters, such as a shortcut that only saves time. Read the
list for `src/gate` first, then the other files marked `critical` in `.focus.json`,
and add a test case where a missed bug could loosen the gate.

`FILES` limits a run to packages or files: `make mutants FILES=src/gate` after a change
to the gate, or `make mutants FILES="src/gate/policy.go src/merge.go"`. Like the tests,
it needs a non-root user.

## focus

`.github/workflows/focus.yml` comments on every pull request which changes need a
careful look, using [focus](https://github.com/MKuckert/focus). It compares the change
with the map function by function, shows moved code as moved, and links a report with
every diff. It informs only and never blocks. Pull requests from forks get the summary
in the job instead, because their token is read-only.

`.focus.json` holds what matters in this repository:

- `areas` lists the code to read closely, with what to check there. `critical` is for
  code that decides or delivers allow and deny, `high` for `edit --merge`, which writes
  and approves policy, installing the hook, the agent loops' approval, the cloud loop's
  instructions, starting agents in the sandbox, configuration, dependencies and CI.
  `medium` comes last: other operator commands around the gate (`attest`, `edit`, `add`,
  `selfcheck`), the decision log, `make install`, the agent loop's GitHub calls, the
  helpers that skip tests, and `go.sum`, whose hashes Go checks against its checksum
  database and which changes with `go.mod`.
- `patterns` marks single lines anywhere in the tests. A new `t.Skip`, `testenv.Needs`
  or `testenv.NeedsNonRoot` is listed as `medium`, so check that its condition really
  tests the environment.
- Everything else is skimmed. Nothing is marked `safe`, so no change is left out.

focus reads this file from the target branch, so a pull request cannot loosen its own
review, and a new entry counts only after it is merged. Until then, the report has a
switch that rates the change with the new map. Keep in mind:

- Every file has a decision. `make test` fails when a tracked file is neither in
  the map nor in the `unmarked` list of `src/focusmap_test.go`, or when an entry
  matches nothing.
- Every file in `src/gate` except tests must be `critical`; `make test` fails otherwise.
- The map names whole files, because a new function in a marked file must be marked too.
  Only the functions that changed are listed, but a help text in a critical file still
  counts as critical. Keep code that decides in `src/gate`, and code that only parses
  flags, prints or explains out of the marked files in `src`: `main.go` is marked,
  `cli.go` is not.
- Test files belong to no area, so changed expectations in the test tables are skimmed.

The workflow follows the `main` branch of focus, although it can write to pull requests:
both repositories have the same owner.

## Review Map

`.github/workflows/reviewmap.yml` runs [Review Map](https://github.com/yuvraj-ships/reviewmap)
next to focus for a short trial, to decide which of the two stays. Every pull request
gets one comment from each. Both only inform.

`.reviewmap.json` says the same as `.focus.json`, and is read from the base branch too:

- `watch` holds the paths of all areas, with the level and the check as `note`. Change
  both maps together: `make test` fails when a file has another level in one of them.
- `custom` lists new calls of `testenv.Needs`. A new `t.Skip` is found by a general rule.
- `rules` tunes the general rules, which focus doesn't have. `placeholder` is off because
  the word is regular vocabulary here (`{{VERSION}}`, the wrapper path in the extensions).
  `expectation-changed` is low because it only sees reworded test messages, not the
  expected decisions in the test tables. `error-handling-removed` is medium because it
  also fires when code only moves to another file.

The action is pinned to a commit, because it can write to pull requests and has another
owner. Read the changes before moving the pin.

To end the trial, remove the workflow, the map and the section here of the tool that goes,
its entries in the map that stays and in `AGENTS.md`, and
`TestReviewMapAgreesWithFocusMap`. If focus goes, `TestFocusMapCoversEveryFile` has to
check `.reviewmap.json` instead.

## goreleaser

goreleaser is used to build and release the shizo binary. It is configured via the
`.goreleaser.yaml` file in the root of the repository.

### GitHub Actions

The release job runs `goreleaser release --clean` on `v*` tags using the
workflow's built-in `GITHUB_TOKEN`. The job requires
`permissions: contents: write` and a full checkout (`fetch-depth: 0`) so the
changelog can be generated from history.

Its last step tells the `MKuckert/homebrew-tap` repository to bump the shizo
formula. `GITHUB_TOKEN` has no rights there, so the step uses the secret
`BUMP_TAP_TOKEN`: a PAT with read and write access to contents, on the tap
repository only. The step is skipped without the secret, and an error in it
doesn't fail the release, because the artifacts are already published; bump the
tap by hand then.

### GitHub Pages

The `pages` job builds the site with `make site` and publishes `public/` via
`actions/deploy-pages`. Like the release job it uses a full checkout
(`fetch-depth: 0`), because `make site` resolves the `{{VERSION}}` placeholder
from release tags. In the repository settings, set Pages → Source to
"GitHub Actions".
