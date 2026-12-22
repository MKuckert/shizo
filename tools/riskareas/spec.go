package main

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// The risk-area map (docs/tooling/RISK-AREAS.md). Pure parsing and matching.

type area struct {
	Name    string
	Why     string
	files   []string    // globs, or directory prefixes ending in "/"
	symbols []symbolSel // Go declarations, followed through the files of a package
}

type symbolSel struct{ dir, pattern string }

// parseSpec reads the line-oriented map:
//
//	area NAME WHY...
//	file GLOB...
//	symbol PACKAGE_DIR NAME...
func parseSpec(text string) ([]*area, error) {
	var areas []*area
	for i, raw := range strings.Split(text, "\n") {
		f := strings.Fields(raw)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		fail := func(msg string) ([]*area, error) { return nil, fmt.Errorf("line %d: %s", i+1, msg) }
		if f[0] == "area" {
			if len(f) < 3 {
				return fail("area needs a name and a reason")
			}
			if slices.ContainsFunc(areas, func(a *area) bool { return a.Name == f[1] }) {
				return fail("duplicate area " + f[1])
			}
			areas = append(areas, &area{Name: f[1], Why: strings.Join(f[2:], " ")})
			continue
		}
		if len(areas) == 0 {
			return fail(f[0] + " before the first area")
		}
		a := areas[len(areas)-1]
		args := f[1:]
		switch {
		case f[0] == "file" && len(args) >= 1:
			a.files = append(a.files, args...)
		case f[0] == "symbol" && len(args) >= 2:
			for _, p := range args[1:] {
				a.symbols = append(a.symbols, symbolSel{path.Clean(args[0]), p})
			}
			args = args[1:]
		default:
			return fail("expected `area NAME WHY`, `file GLOB...` or `symbol DIR NAME...`")
		}
		for _, p := range args {
			if _, err := path.Match(p, ""); err != nil {
				return fail("bad pattern " + p)
			}
		}
	}
	for _, a := range areas {
		if len(a.files)+len(a.symbols) == 0 {
			return nil, fmt.Errorf("area %s selects nothing", a.Name)
		}
	}
	return areas, nil
}

// mergeSpecs unions maps, so a branch can add coverage but not remove any
// before its change to the map is merged. The first map's order and reasons win.
func mergeSpecs(specs ...[]*area) []*area {
	var out []*area
	for _, spec := range specs {
		for _, a := range spec {
			i := slices.IndexFunc(out, func(o *area) bool { return o.Name == a.Name })
			if i < 0 {
				c := *a
				out = append(out, &c)
				continue
			}
			out[i].files = append(slices.Clone(out[i].files), a.files...)
			out[i].symbols = append(slices.Clone(out[i].symbols), a.symbols...)
		}
	}
	return out
}

func isTest(p string) bool { return strings.HasSuffix(p, "_test.go") }

// matchFile reports whether glob selects p. Go tests only match a glob that
// spells out _test.go; reports list them separately.
func matchFile(glob, p string) bool {
	if p == "" || isTest(p) && !isTest(glob) {
		return false
	}
	if strings.HasSuffix(glob, "/") {
		return strings.HasPrefix(p, glob)
	}
	ok, _ := path.Match(glob, p)
	return ok
}

func (a *area) hasFile(p string) bool {
	return slices.ContainsFunc(a.files, func(g string) bool { return matchFile(g, p) })
}

// symbolPatterns returns the symbol patterns that apply to Go file p.
func (a *area) symbolPatterns(p string) []string {
	var out []string
	if strings.HasSuffix(p, ".go") && !isTest(p) {
		for _, s := range a.symbols {
			if s.dir == path.Dir(p) {
				out = append(out, s.pattern)
			}
		}
	}
	return out
}
