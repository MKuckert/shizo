# Continuous Integration

CI runs on GitHub Actions (`.github/workflows/ci.yml`): `make test` on every
push and pull request, the site deploy on `main`, and a release on `v*` tags.

## Review Map

`.github/workflows/reviewmap.yml` comments on every pull request which files need
a careful look, using [Review Map](https://github.com/yuvraj-ships/reviewmap). It
informs only and never blocks. Pull requests from forks get the report in the job
summary instead, because their token is read-only.

`.reviewmap.json` holds what matters in this repository:

- `watch` sets the lowest level a file can get. `critical` is for code that decides
  or delivers allow and deny, `high` for files that are only partly critical and
  for configuration, dependencies and CI.
- `team.checklists` says what to check there. The items appear as tick boxes.

The action reads this file from the base branch, so a pull request cannot loosen
its own review, and a new entry counts only after it is merged. Keep in mind:

- A new source file starts unmarked. Add it when it belongs to the gate.
- Only a renamed file's new path is checked, so update the entry with the rename.
- Watched files are marked as a whole. Inline warnings come only from Review Map's
  general rules.

The action is pinned to a commit, because it can write to pull requests. Read the
changes before moving the pin.

## goreleaser

goreleaser is used to build and release the shizo binary. It is configured via the
`.goreleaser.yaml` file in the root of the repository.

### GitHub Actions

The release job runs `goreleaser release --clean` on `v*` tags using the
workflow's built-in `GITHUB_TOKEN`; no PAT is needed. The job requires
`permissions: contents: write` and a full checkout (`fetch-depth: 0`) so the
changelog can be generated from history.

### GitHub Pages

The `pages` job builds the site with `make site` and publishes `public/` via
`actions/deploy-pages`. Like the release job it uses a full checkout
(`fetch-depth: 0`), because `make site` resolves the `{{VERSION}}` placeholder
from release tags. In the repository settings, set Pages → Source to
"GitHub Actions".
