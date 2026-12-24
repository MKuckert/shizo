package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"

	"golang.org/x/term"

	shizo "shizo"
)

const docsUsage = `shizo docs — view the embedded operator documentation.

usage: shizo docs [slug]

With no argument, lists the available slugs with their titles. With a slug,
prints that doc to stdout — through $PAGER (falling back to less) when
stdout is a terminal, raw otherwise. Exit 2 on an unknown slug.

The docs are compiled into the binary (docs/*.md), so this works from a bare
release install. Slugs are the doc filenames lowercased without .md.`

type docEntry struct{ slug, title, text string }

func docsEntries() []docEntry {
	files, _ := fs.Glob(shizo.Docs, "docs/*.md")
	var out []docEntry
	for _, file := range files {
		data, _ := shizo.Docs.ReadFile(file)
		slug := strings.ToLower(strings.TrimSuffix(path.Base(file), ".md"))
		out = append(out, docEntry{slug, firstHeading(string(data), slug), string(data)})
	}
	slices.SortFunc(out, func(a, b docEntry) int { return strings.Compare(a.slug, b.slug) })
	return out
}

func firstHeading(doc, fallback string) string {
	for _, line := range strings.Split(doc, "\n") {
		if h, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			return strings.TrimSpace(h)
		}
	}
	return fallback
}

func runDocs(c *cli, args []string) int {
	if len(args) > 1 {
		fmt.Fprintf(c.stderr, "shizo: docs takes at most one slug\n\n%s\n", docsUsage)
		return 2
	}
	entries := docsEntries()
	if len(args) == 0 {
		width := 0
		for _, e := range entries {
			width = max(width, len(e.slug))
		}
		for _, e := range entries {
			fmt.Fprintf(c.stdout, "%-*s  %s\n", width, e.slug, e.title)
		}
		return 0
	}
	i := slices.IndexFunc(entries, func(e docEntry) bool { return e.slug == args[0] })
	if i < 0 {
		fmt.Fprintf(c.stderr, "shizo: unknown doc %q — run `shizo docs` for slugs\n", args[0])
		return 2
	}
	if !isTerminal(c.stdout) || !c.page(entries[i].text) {
		fmt.Fprint(c.stdout, entries[i].text)
	}
	return 0
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// page reports whether a pager showed the text.
func (c *cli) page(text string) bool {
	for _, pager := range []string{os.Getenv("PAGER"), "less"} {
		argv := strings.Fields(pager)
		if len(argv) == 0 {
			continue
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(text), c.stdout, c.stderr
		if cmd.Run() == nil {
			return true
		}
	}
	return false
}
