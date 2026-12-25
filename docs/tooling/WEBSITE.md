# Website

The website is a landing page: what shizo decides, why that beats a prompt, how to get
started, and the most important terms. For everything else it links to `docs/` on the
`main` branch, so a renamed page or heading there needs a change here. A minimal Go
static-site generator in `cmd/ssg/` builds it. The generator compiles HTML
templates and SCSS into a ready-to-serve `public/` directory with no runtime
dependencies beyond Go itself.

## Build and preview

```sh
make site                                       # build to public/
make site-serve                                 # build + serve on localhost:8080
cd cmd/ssg && go run . -root ../.. -version v0.6 build   # pin the version
```

Every build recreates `public/` from scratch. There is no live reload: run the command
again and refresh the browser. Without a release tag in the checkout, pass `-version`.

## Source layout

```
cmd/ssg/
  main.go           single-file SSG
  go.mod / go.sum   separate Go module (uses go-scss/scss)

site/
  templates/
    layout.html     base HTML layout (head, body wrapper)
  content/
    index.html      landing page (raw HTML fragment, inserted as .Content)
  assets/scss/
    main.scss       styles — variables, layout, code blocks, responsive
  static/           static assets copied verbatim to public/ (favicon, images)

public/             generated output (gitignored)
```

## How the generator works

The build pipeline has three stages, each a plain function in `main.go`:

1. **renderPages** — parses `site/templates/layout.html` as a Go
   `html/template`, reads each `.html` file in `site/content/`, and executes
   the template with the file's body as `{{.Content}}`. Content files are raw
   HTML fragments, not templates themselves — the only dynamic part is the
   `{{VERSION}}` placeholder, substituted before rendering with the current
   release version (by default the latest reachable git tag,
   overridable with `-version`) so the release link in `index.html`
   cannot drift.

2. **compileSCSS** — compiles `site/assets/scss/main.scss` to
   `public/css/main.css` using `go-scss/scss` (pure Go, CGO=0) in compressed
   mode. SCSS variables control the color palette, fonts, and responsive
   breakpoint.

3. **copyStatic** — copies everything in `site/static/` to the output root.

## Dependencies

The SSG has its own `go.mod` in `cmd/ssg/`, separate from the CLI's module at the
repo root, so neither pulls in what the other needs. It uses
[go-scss/scss](https://github.com/go-scss/scss), a pure-Go SCSS compiler.
If it ever falls short, shelling out to `dart-sass` is the documented fallback
(see `docs/research/static-site-generator.md`).

## Deployment

`public/` is the directory GitHub Pages serves. The `pages` CI job builds it
with `make site` on every push to `main` and deploys it (see
`docs/tooling/CI.md`).
