package main

import (
	"maps"
	"slices"
)

var strictness = map[string]int{verbAllow: 0, verbAsk: 1, verbDeny: 2}

type override struct {
	global rule
	by     []rule
}

func overrideID(r rule) string { return r.action + " " + r.key() }

func (c *config) overridable() []rule {
	if c.sandboxMode != "nono" {
		return nil
	}
	return slices.Concat(c.rules[verbDeny], c.rules[verbAsk])
}

func (c *config) findOverrides(global *config) {
	own := slices.Concat(c.rules[verbAsk], c.rules[verbAllow])
	for _, g := range global.overridable() {
		by := slices.DeleteFunc(slices.Clone(own), func(r rule) bool { return !overrides(r, g) })
		if len(by) > 0 {
			c.overrides[overrideID(g)] = override{g, by}
		}
	}
}

func (c *config) sortedOverrides() []override {
	var out []override
	for _, id := range slices.Sorted(maps.Keys(c.overrides)) {
		out = append(out, c.overrides[id])
	}
	return out
}

func overrideNote(global rule) string { return "overrides global: " + renderRule(global) }

func overrides(project, global rule) bool {
	return strictness[project.action] < strictness[global.action] && !hasLeadingOrInnerANY(project) && covers(global, project)
}

func (r rule) applies(argv []string, resolved string, stdinFed bool) bool {
	return matchRule(argv, resolved, stdinFed, r) &&
		!slices.ContainsFunc(r.overriddenBy, func(e rule) bool { return matchRule(argv, resolved, stdinFed, e) })
}

func ruleShape(r rule) (words []string, open bool, flag string) {
	head, rest := r.split()
	for _, t := range head {
		words = append(words, t.text)
	}
	if len(rest) == 2 && rest[0].kind == tokHAS {
		flag = rest[1].text
	}
	return words, len(rest) > 0, flag
}

func hasLeadingOrInnerANY(r rule) bool {
	i := slices.IndexFunc(r.tokens, func(t ruleToken) bool { return t.kind == tokANY })
	return i == 0 || i > 0 && i < len(r.tokens)-1
}

func covers(have, opt rule) bool {
	argv, open, flag := ruleShape(opt)
	if len(argv) == 0 {
		return false
	}
	last := have.tokens[len(have.tokens)-1].kind
	words, haveOpen, haveFlag := ruleShape(have)
	switch {
	case haveFlag != "":
		if flag != "" {
			argv = append(argv, flag)
		}
	case last == tokANY:
	case open:
		return false
	case haveOpen && len(words) == 0 && len(have.tokens) > len(argv):
		return false
	}
	return matchRule(argv, argv[0], opt.stdinOnly, have)
}
