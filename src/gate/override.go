package gate

import (
	"maps"
	"slices"
)

var Strictness = map[string]int{VerbAllow: 0, VerbAsk: 1, VerbDeny: 2}

type Override struct {
	Global Rule
	By     []Rule
}

func OverrideID(r Rule) string { return r.Action + " " + r.Key() }

func (c *Config) Overridable() []Rule {
	if c.SandboxMode != "nono" {
		return nil
	}
	return slices.Concat(c.Rules[VerbDeny], c.Rules[VerbAsk])
}

func (c *Config) FindOverrides(global *Config) {
	own := slices.Concat(c.Rules[VerbAsk], c.Rules[VerbAllow])
	for _, g := range global.Overridable() {
		by := slices.DeleteFunc(slices.Clone(own), func(r Rule) bool { return !Overrides(r, g) })
		if len(by) > 0 {
			c.Overrides[OverrideID(g)] = Override{g, by}
		}
	}
}

func (c *Config) SortedOverrides() []Override {
	var out []Override
	for _, id := range slices.Sorted(maps.Keys(c.Overrides)) {
		out = append(out, c.Overrides[id])
	}
	return out
}

func OverrideNote(global Rule) string { return "overrides global: " + RenderRule(global) }

func Overrides(project, global Rule) bool {
	return Strictness[project.Action] < Strictness[global.Action] && !hasLeadingOrInnerANY(project) && Covers(global, project)
}

func (r Rule) applies(argv []string, resolved string, stdinFed bool) bool {
	return MatchRule(argv, resolved, stdinFed, r) &&
		!slices.ContainsFunc(r.OverriddenBy, func(e Rule) bool { return MatchRule(argv, resolved, stdinFed, e) })
}

func RuleShape(r Rule) (words []string, open bool, flag string) {
	head, rest := r.Split()
	for _, t := range head {
		words = append(words, t.Text)
	}
	if len(rest) == 2 && rest[0].Kind == TokHAS {
		flag = rest[1].Text
	}
	return words, len(rest) > 0, flag
}

func hasLeadingOrInnerANY(r Rule) bool {
	i := slices.IndexFunc(r.Tokens, func(t RuleToken) bool { return t.Kind == TokANY })
	return i == 0 || i > 0 && i < len(r.Tokens)-1
}

func Covers(have, opt Rule) bool {
	argv, open, flag := RuleShape(opt)
	if len(argv) == 0 {
		return false
	}
	last := have.Tokens[len(have.Tokens)-1].Kind
	words, haveOpen, haveFlag := RuleShape(have)
	switch {
	case haveFlag != "":
		if flag != "" {
			argv = append(argv, flag)
		}
	case last == TokANY:
	case open:
		return false
	case haveOpen && len(words) == 0 && len(have.Tokens) > len(argv):
		return false
	}
	return MatchRule(argv, argv[0], opt.StdinOnly, have)
}
