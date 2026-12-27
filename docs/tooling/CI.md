# Continuous Integration

CI runs on GitHub Actions (`.github/workflows/ci.yml`): `make test` and
`make complexity` on every pull request and push to `main`, the site deploy on
`main`, and a release on `v*` tags. Mutation testing runs weekly.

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
list for `src/gate` first, then the other files marked `critical` in `.reviewmap.json`,
and add a test case where a missed bug could loosen the gate.

`FILES` limits a run to packages or files: `make mutants FILES=src/gate` after a change
to the gate, or `make mutants FILES="src/gate/policy.go src/merge.go"`. Like the tests,
it needs a non-root user.

## Review Map

`.github/workflows/reviewmap.yml` comments on every pull request which files need
a careful look, using [Review Map](https://github.com/yuvraj-ships/reviewmap). It
informs only and never blocks. Pull requests from forks get the report in the job
summary instead, because their token is read-only.

`.reviewmap.json` holds what matters in this repository:

- `watch` sets the lowest level a file can get. `critical` is for code that decides
  or delivers allow and deny, `high` for `edit --merge`, which writes and approves
  policy, installing the hook, the agent loops' approval, the cloud loop's
  instructions, starting agents in the sandbox, configuration, dependencies and CI.
  `medium` files are listed, but don't count as needing a careful look: other
  operator commands around the gate (`attest`, `edit`, `add`, `selfcheck`),
  `make install`, the agent loop's GitHub calls, the decision log, and `go.sum`,
  whose hashes Go checks against its checksum database and which changes with `go.mod`.
- `team.checklists` says what to check there. The items appear as tick boxes.
- `rules` tunes Review Map's general rules. `placeholder` is off because the word is
  regular vocabulary here (`{{VERSION}}`, the wrapper path in the extensions). That
  also silences its hint for stubs such as `panic("not implemented")`.
  `expectation-changed` is low because it only sees reworded test messages, not the
  expected decisions in the test tables. `error-handling-removed` is medium because
  it also fires when code only moves to another file.
- `custom` adds rules of our own.

The action reads this file from the base branch, so a pull request cannot loosen
its own review, and a new entry counts only after it is merged. Keep in mind:

- Every file has a decision. `make test` fails when a tracked file is neither in
  the map nor in the `unmarked` list of `src/reviewmap_test.go`, when an entry
  matches nothing, or when a file marked `high` or above has no checklist. Unmarked
  files stay out of the map because Review Map calls every listed file sensitive,
  even at `low`.
- Only a renamed file's new path is checked, so update the entry with the rename.
- Every file in `src/gate` except tests must be `critical`; `make test` fails otherwise.
- Watched files are marked as a whole, so one help text in a critical file marks the
  file. Keep code that decides in `src/gate`, and code that only parses flags, prints or
  explains out of the watched files in `src`: `main.go` is watched, `cli.go` is not.
- Inline warnings come only from general and `custom` rules. A new `t.Skip` counts
  as a test being switched off. Tests that need something from their environment call
  `testenv.Needs` or `testenv.NeedsNonRoot` instead; new calls, and changes to the
  conditions there, are listed as `medium`, so check that they really test the
  environment.

The action is pinned to a commit, because it can write to pull requests. Read the
changes before moving the pin.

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
