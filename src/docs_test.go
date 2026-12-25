package main

import (
	"slices"
	"strings"
	"testing"

	shizo "shizo"
)

func TestFirstHeading(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{"# Title\nbody\n", "Title"},
		{"\n  # Indented\n# Later\n", "Indented"},
		{"## not top-level\nbody\n", "fallback"},
		{"no heading at all\n", "fallback"},
	} {
		if got := firstHeading(tc.doc, "fallback"); got != tc.want {
			t.Errorf("firstHeading(%q) = %q, want %q", tc.doc, got, tc.want)
		}
	}
}

func TestRunDocs(t *testing.T) {
	f := newFixture(t)
	f.run(0, "claude_code_hooks", "", "docs")
	list := f.out
	var slugs []string
	for _, e := range docsEntries() {
		slugs = append(slugs, e.slug)
		if e.title == "" || !strings.Contains(list, e.slug) || !strings.Contains(list, e.title) {
			t.Errorf("list misses %q, titled %q", e.slug, e.title)
		}
		want, err := shizo.Docs.ReadFile("docs/" + strings.ToUpper(e.slug) + ".md")
		if err != nil {
			t.Fatal(err)
		}
		f.run(0, "", "", "docs", e.slug)
		if f.out != string(want) {
			t.Errorf("content mismatch for %q", e.slug)
		}
	}
	if len(slugs) == 0 || !slices.IsSorted(slugs) {
		t.Errorf("slugs = %q, want them sorted", slugs)
	}
	f.run(2, "", "nope", "docs", "nope")
	f.run(2, "", "", "docs", "rules", "extra")
}
