package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"slices"
	"strings"
	"unicode"
)

type report struct {
	Base, Head string
	PR         string // pull request URL, or ""
	Areas      []*area
	Warnings   []string
	Findings   []finding
	changes    []change
}

type areaGroup struct {
	Area     *area
	Findings []finding
}

// Groups returns the touched areas in map order.
func (r *report) Groups() []areaGroup {
	var out []areaGroup
	for _, f := range r.Findings {
		if n := len(out); n == 0 || out[n-1].Area != f.Area {
			out = append(out, areaGroup{Area: f.Area})
		}
		g := &out[len(out)-1]
		g.Findings = append(g.Findings, f)
	}
	return out
}

// Lines counts changed lines: all of them, and those in at least one area.
func (r *report) Lines() (n struct{ Risky, Total int }) {
	for _, c := range r.changes {
		a, d := c.count()
		n.Total += a + d
	}
	seen := map[string]bool{}
	for _, f := range r.Findings {
		for _, h := range f.Change.Hunks {
			for _, l := range h.Lines {
				if l.Risky {
					seen[fmt.Sprintf("%s\x00%d\x00%d", f.Change.Path(), l.Old, l.New)] = true
				}
			}
		}
	}
	n.Risky = len(seen)
	return n
}

type fileStat struct {
	Path           string
	Notes          []string
	Added, Removed int
}

// Rest lists the changed files without any finding.
func (r *report) Rest() []fileStat {
	var out []fileStat
	for _, c := range r.changes {
		if slices.ContainsFunc(r.Findings, func(f finding) bool { return f.Change.Path() == c.Path() }) {
			continue
		}
		a, d := c.count()
		out = append(out, fileStat{c.Path(), c.Notes, a, d})
	}
	return out
}

// LostTests lists Go test files that lost lines: a weakened test can hide a
// regression in any area.
func (r *report) LostTests() []fileStat {
	var out []fileStat
	for _, s := range r.Rest() {
		if isTest(s.Path) && s.Removed > 0 {
			out = append(out, s)
		}
	}
	return out
}

// anchor is the finding's first risky line, preferring the head side, and the
// last risky line of the same hunk. line is 0 if there is no head line.
func (f finding) anchor() (side string, from, to int) {
	for _, s := range []string{"R", "L"} {
		for _, h := range f.Change.Hunks {
			for _, l := range h.Lines {
				n := l.New
				if s == "L" {
					n = l.Old
				}
				if !l.Risky || n == 0 {
					continue
				}
				if from == 0 {
					from = n
				}
				to = n
			}
			if from != 0 {
				return s, from, to
			}
		}
	}
	return "", 0, 0
}

// Link points at the finding in the pull request's Files changed tab.
func (r *report) Link(f finding) string {
	if r.PR == "" {
		return ""
	}
	side, from, _ := f.anchor()
	url := fmt.Sprintf("%s/files#diff-%x", r.PR, sha256.Sum256([]byte(f.Change.Path())))
	if from != 0 {
		url += fmt.Sprintf("%s%d", side, from)
	}
	return url
}

func (r *report) Headline() string {
	groups := len(r.Groups())
	if groups == 0 {
		return "No risk area touched"
	}
	s := "s"
	if groups == 1 {
		s = ""
	}
	return fmt.Sprintf("%d risk area%s touched", groups, s)
}

// mdText keeps names from the branch from breaking out of a table cell or
// code span.
func mdText(s string) string {
	return strings.NewReplacer("`", "'", "|", "\\|", "\n", " ", "\r", " ").Replace(visible(s))
}

func mdCode(s string) string { return "`" + mdText(s) + "`" }

const maxRest = 50

func (r *report) markdown() string {
	var b strings.Builder
	n := r.Lines()
	fmt.Fprintf(&b, "### %s\n\n", r.Headline())
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "> [!WARNING]\n> %s\n\n", mdText(w))
	}
	if len(r.Findings) > 0 {
		fmt.Fprintf(&b, "Read these %d of %d changed lines closely.\n\n", n.Risky, n.Total)
		for _, g := range r.Groups() {
			fmt.Fprintf(&b, "**%s**: %s\n\n| Where | Changed | Lines |\n| --- | --- | --- |\n", mdText(g.Area.Name), mdText(g.Area.Why))
			for _, f := range g.Findings {
				where := mdCode(f.Change.Path())
				if url := r.Link(f); url != "" {
					where = "[" + where + "](" + url + ")"
				}
				fmt.Fprintf(&b, "| %s | %s | +%d −%d |\n", where, mdText(f.What()), f.Added, f.Removed)
			}
			b.WriteString("\n")
		}
	} else {
		fmt.Fprintf(&b, "None of the %d changed lines are in a mapped area.\n\n", n.Total)
	}
	if lost := r.LostTests(); len(lost) > 0 {
		b.WriteString("Tests that lost lines, so check that no case was weakened: ")
		for i, s := range lost {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s −%d", mdCode(s.Path), s.Removed)
		}
		b.WriteString("\n\n")
	}
	if rest := r.Rest(); len(rest) > 0 {
		fmt.Fprintf(&b, "<details><summary>%d changed files outside the risk areas</summary>\n\n", len(rest))
		for i, s := range rest {
			if i == maxRest {
				fmt.Fprintf(&b, "- and %d more\n", len(rest)-maxRest)
				break
			}
			fmt.Fprintf(&b, "- %s +%d −%d", mdCode(s.Path), s.Added, s.Removed)
			if len(s.Notes) > 0 {
				fmt.Fprintf(&b, " (%s)", mdText(strings.Join(s.Notes, ", ")))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n</details>\n\n")
	}
	fmt.Fprintf(&b, "<sub>Areas are mapped in `%s`. Commit %.8s.</sub>\n", specPath, r.Head)
	return b.String()
}

// What names the changed symbols, or notes, of a finding.
func (f finding) What() string {
	const most = 8
	parts := f.Symbols
	if f.Change.Old == "" || f.Change.New == "" {
		parts = nil // the note says it all
	}
	if n := len(parts) - most; n > 0 {
		parts = append(slices.Clone(parts[:most]), fmt.Sprintf("%d more", n))
	}
	parts = slices.Concat(parts, f.Change.Notes)
	if len(parts) == 0 {
		return "file"
	}
	return strings.Join(parts, ", ")
}

// GitHub shows at most 10 warnings per step.
const maxAnnotations = 10

// annotations renders workflow commands, which GitHub shows inline in the
// Files changed tab without any write permission.
func (r *report) annotations() string {
	data := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	prop := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
	var b strings.Builder
	n := 0
	for _, f := range r.Findings {
		side, from, to := f.anchor()
		if f.Change.New == "" || n == maxAnnotations {
			continue // no head line to attach to; the report still lists it
		}
		if side != "R" { // only deletions: use the line now at that place
			from, to = f.deletionPoint(), 0
		}
		n++
		fmt.Fprintf(&b, "::warning file=%s,line=%d", prop.Replace(f.Change.New), max(from, 1))
		if to > from {
			fmt.Fprintf(&b, ",endLine=%d", to)
		}
		fmt.Fprintf(&b, ",title=%s::%s\n", prop.Replace("Risk area: "+f.Area.Name), data.Replace(f.Area.Why))
	}
	return b.String()
}

// deletionPoint is the last head line before the first risky deletion.
func (f finding) deletionPoint() int {
	at := 0
	for _, h := range f.Change.Hunks {
		for _, l := range h.Lines {
			if l.Risky {
				return at
			}
			at = max(at, l.New)
		}
	}
	return at
}

// visible spells out control and formatting characters, such as the
// bidirectional overrides that make code read differently from how it runs.
func visible(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c != '\t' && (unicode.IsControl(c) || unicode.Is(unicode.Cf, c)) {
			fmt.Fprintf(&b, "⟨U+%04X⟩", c)
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

//go:embed viewer.html
var viewerHTML string

var viewer = template.Must(template.New("viewer").Funcs(template.FuncMap{
	"visible": visible,
	"short":   func(s string) string { return fmt.Sprintf("%.8s", s) },
	"class": func(l line) string {
		c := map[byte]string{'+': "add", '-': "del", '\\': "meta"}[l.Kind]
		if c != "" && c != "meta" && !l.Risky {
			c += " aside"
		}
		return c
	},
	"sign": func(l line) string { return string(rune(l.Kind)) },
}).Parse(viewerHTML))

func (r *report) html(w io.Writer) error { return viewer.Execute(w, r) }
