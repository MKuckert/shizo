package main

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"
)

// Pure detection: which changed lines fall into which area.

type line struct {
	Kind     byte // ' ', '+', '-', or '\\' for git's no-newline marker
	Old, New int  // 1-based; 0 on the side the line is absent from
	Text     string
	Risky    bool
}

type hunk struct {
	Header string
	Lines  []line
}

// change is one changed file. Old or New is "" for an added or deleted file.
type change struct {
	Old, New       string
	Notes          []string // changes without lines: rename, mode, deletion
	Hunks          []hunk
	oldSrc, newSrc string // only loaded for Go files
}

func (c change) Path() string {
	if c.New != "" {
		return c.New
	}
	return c.Old
}

func (c change) count() (added, removed int) {
	for _, h := range c.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case '+':
				added++
			case '-':
				removed++
			}
		}
	}
	return
}

// finding is one file's changes inside one area.
type finding struct {
	Area           *area
	Change         change // Hunks reduced to those with risky lines, marked
	Symbols        []string
	Added, Removed int
	ID             string // content hash: stable across pushes until the change itself moves
}

// span is an inclusive line range of a named declaration.
type span struct {
	name     string
	from, to int
}

// goSymbols lists the top-level declarations of a Go file, doc comments
// included. Methods are named Type.Method. A name in a grouped declaration
// spans the whole group: inserting an iota constant changes its neighbours.
func goSymbols(src string) ([]span, error) {
	if src == "" { // absent side, or not a Go file
		return nil, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []span
	add := func(name string, n ast.Node, doc *ast.CommentGroup) {
		from := n.Pos()
		if doc != nil {
			from = doc.Pos()
		}
		// PositionFor(.., false) ignores //line directives, which could
		// otherwise move a declaration out of its area.
		out = append(out, span{name, fset.PositionFor(from, false).Line, fset.PositionFor(n.End(), false).Line})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				name = receiver(d.Recv.List[0].Type) + "." + name
			}
			add(name, d, d.Doc)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					add(s.Name.Name, d, d.Doc)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n.Name, d, d.Doc)
					}
				}
			}
		}
	}
	return out, nil
}

func receiver(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.StarExpr:
		return receiver(e.X)
	case *ast.IndexExpr:
		return receiver(e.X)
	case *ast.IndexListExpr:
		return receiver(e.X)
	case *ast.Ident:
		return e.Name
	}
	return "?"
}

// matchSymbol: a type's name also selects its methods.
func matchSymbol(pattern, name string) bool {
	if ok, _ := path.Match(pattern, name); ok {
		return true
	}
	recv, _, isMethod := strings.Cut(name, ".")
	return isMethod && pattern == recv
}

func selectSpans(all []span, patterns []string) []span {
	var out []span
	for _, s := range all {
		if slices.ContainsFunc(patterns, func(p string) bool { return matchSymbol(p, s.name) }) {
			out = append(out, s)
		}
	}
	return out
}

// detect returns the findings in area order. Both sides of the diff count: a
// deleted check is found where it was, a moved one also where it went.
func detect(areas []*area, changes []change) []finding {
	var out []finding
	for _, a := range areas {
		for _, c := range changes {
			whole := a.hasFile(c.Old) || a.hasFile(c.New)
			pats := append(a.symbolPatterns(c.Old), a.symbolPatterns(c.New)...)
			if !whole && len(pats) == 0 {
				continue
			}
			oldSpans, errOld := goSymbols(c.oldSrc)
			newSpans, errNew := goSymbols(c.newSrc)
			if !whole {
				if errOld != nil || errNew != nil {
					whole = true // unverifiable: treat all of it as risky
					c.Notes = append(slices.Clone(c.Notes), "Go parse error, so the whole file counts")
				}
				oldSpans, newSpans = selectSpans(oldSpans, pats), selectSpans(newSpans, pats)
			}
			if f, ok := mark(a, c, whole, oldSpans, newSpans); ok {
				out = append(out, f)
			}
		}
	}
	return out
}

// mark reduces c to its risky lines: all of them if whole, else those inside
// the spans. The spans name the touched declarations either way.
func mark(a *area, c change, whole bool, oldSpans, newSpans []span) (finding, bool) {
	f := finding{Area: a, Change: c}
	f.Change.Hunks = nil
	if !whole {
		f.Change.Notes = nil // a rename or chmod is not a change to a symbol
	}
	hit := func(spans []span, n int) bool {
		found := false
		for _, s := range spans {
			if s.from <= n && n <= s.to {
				found = true
				if !slices.Contains(f.Symbols, s.name) {
					f.Symbols = append(f.Symbols, s.name)
				}
			}
		}
		return found
	}
	id := sha256.New()
	fmt.Fprintf(id, "%s\x00%s\x00%s\x00%q\x00", a.Name, c.Old, c.New, f.Change.Notes)
	for _, h := range c.Hunks {
		risky := false
		lines := slices.Clone(h.Lines)
		for i := range lines {
			l := &lines[i]
			switch l.Kind {
			case '+':
				if l.Risky = hit(newSpans, l.New) || whole; l.Risky {
					f.Added++
				}
			case '-':
				if l.Risky = hit(oldSpans, l.Old) || whole; l.Risky {
					f.Removed++
				}
			}
			if l.Risky {
				risky = true
				fmt.Fprintf(id, "%c%s\n", l.Kind, l.Text)
			}
		}
		if risky {
			f.Change.Hunks = append(f.Change.Hunks, hunk{h.Header, lines})
		}
	}
	f.ID = fmt.Sprintf("%x", id.Sum(nil))[:16]
	return f, len(f.Change.Hunks)+len(f.Change.Notes) > 0
}
