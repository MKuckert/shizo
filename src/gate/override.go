package gate

import (
	"maps"
	"slices"
)

func Stricter(verb, than string) bool {
	return slices.Index(verbsByPrecedence, verb) < slices.Index(verbsByPrecedence, than)
}

type Override struct {
	Global Rule
	By     []Rule
}

func overrideID(r Rule) string { return r.Action + " " + r.Key() }

func (t *Tier) overridable() []Rule {
	if t.SandboxMode != "nono" {
		return nil
	}
	return slices.Concat(t.Rules[VerbDeny], t.Rules[VerbAsk])
}

func (t *Tier) FindOverrides(global *Tier) {
	own := slices.Concat(t.Rules[VerbAsk], t.Rules[VerbAllow])
	for _, g := range global.overridable() {
		by := slices.DeleteFunc(slices.Clone(own), func(r Rule) bool { return !r.overrides(g) })
		if len(by) > 0 {
			t.overrides[overrideID(g)] = Override{g, by}
		}
	}
}

func (t *Tier) SortedOverrides() []Override {
	var out []Override
	for _, id := range slices.Sorted(maps.Keys(t.overrides)) {
		out = append(out, t.overrides[id])
	}
	return out
}

func OverrideNote(global Rule) string { return "overrides global: " + global.String() }

func (r Rule) overrides(global Rule) bool {
	return Stricter(global.Action, r.Action) && !hasLeadingOrInnerANY(r) && global.Covers(r)
}

func (p *Policy) Overrides(project, global Rule) bool {
	return p.SandboxMode == "nono" && !global.Project && project.overrides(global)
}

func (t *Tier) OverridersOf(global Rule) []Rule { return t.overrides[overrideID(global)].By }

func (r Rule) applies(argv []string, resolved string, stdinFed bool) bool {
	return matchRule(argv, resolved, stdinFed, r) &&
		!slices.ContainsFunc(r.OverriddenBy, func(e Rule) bool { return matchRule(argv, resolved, stdinFed, e) })
}

func (r Rule) shape() (words []string, open bool, flag string) {
	head, rest := r.split()
	for _, t := range head {
		words = append(words, t.Text)
	}
	if len(rest) == 2 && rest[0].Kind == TokenHAS {
		flag = rest[1].Text
	}
	return words, len(rest) > 0, flag
}

func hasLeadingOrInnerANY(r Rule) bool {
	i := slices.IndexFunc(r.Tokens, func(t RuleToken) bool { return t.Kind == TokenANY })
	return i == 0 || i > 0 && i < len(r.Tokens)-1
}

func (have Rule) Covers(opt Rule) bool {
	argv, open, flag := opt.shape()
	switch {
	case have.Key() == opt.Key():
		return true
	case len(argv) == 0:
		return have.matchesEverything() && (opt.StdinOnly || !have.StdinOnly)
	}
	last := have.Tokens[len(have.Tokens)-1].Kind
	words, haveOpen, haveFlag := have.shape()
	switch {
	case haveFlag != "":
		if flag != "" {
			argv = append(argv, flag)
		}
	case last == TokenANY:
	case open:
		return false
	case haveOpen && len(words) == 0 && len(have.Tokens) > len(argv):
		return false
	}
	return matchRule(argv, argv[0], opt.StdinOnly, have)
}

func (r Rule) matchesEverything() bool { return len(r.Tokens) == 1 && r.Tokens[0].Kind == TokenANY }

func (have Rule) Overlaps(opt Rule) bool {
	words, haveOpen, _ := have.shape()
	argv, open, _ := opt.shape()
	if len(argv) == 0 {
		tailMayReachCommand := len(words) < len(opt.Tokens)
		return haveOpen || tailMayReachCommand || matchRule(words, words[0], true, opt)
	}
	resolved := argv[0]
	if len(words) > 0 && matchCommand(resolved, words[0]) {
		resolved = words[0]
	}
	if len(words) > 0 && !matchCommand(words[0], resolved) {
		return false
	}
	switch {
	case !open:
		return matchRule(argv, resolved, true, have)
	case !haveOpen:
		return matchRule(words, resolved, true, opt)
	}
	for i := range min(len(words), len(argv)) {
		if !matchToken(i, words[i], argv[i], resolved) {
			return false
		}
	}
	return true
}
