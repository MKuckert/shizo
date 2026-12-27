package main

import (
	"path/filepath"
	"slices"

	"shizo/src/gate"
)

func assess(o option, p *gate.Policy) option {
	replaced, kept := splitReplaced(o.rule, p.Rules.ByPrecedence())
	var notes []string
	need := o.rule.Action
	raise := func(verb string) {
		if gate.Stricter(verb, need) {
			need = verb
		}
	}
	for _, r := range replaced {
		raise(r.Action)
		notes = append(notes, "replaces: "+r.String())
	}
	overridden, kept := splitOverridden(o.rule, p, kept)
	for _, r := range overridden {
		if !slices.ContainsFunc(r.OverriddenBy, func(e gate.Rule) bool { return e.Covers(o.rule) }) {
			raise(r.Action)
		}
		notes = append(notes, gate.OverrideNote(r))
	}
	if o.covered = coveringRule(o.rule, need, kept); o.covered != nil {
		return o
	}
	notes = append(notes, o.notes...)
	label := map[string]string{gate.VerbDeny: "still denied: ", gate.VerbAsk: "still asked: "}
	for _, r := range kept {
		if gate.Stricter(r.Action, o.rule.Action) && r.Overlaps(o.rule) && !liftedWithin(r, o.rule) {
			notes = append(notes, label[r.Action]+r.Pattern())
		}
	}
	o.notes = slices.Compact(notes)
	return o
}

func splitReplaced(opt gate.Rule, onFile []gate.Rule) (replaced, kept []gate.Rule) {
	for _, r := range onFile {
		if !r.Project || r.Key() != opt.Key() {
			kept = append(kept, r)
		} else if r.Action != opt.Action {
			replaced = append(replaced, r)
		}
	}
	if len(replaced) == 0 {
		return nil, onFile
	}
	return replaced, kept
}

func splitOverridden(opt gate.Rule, p *gate.Policy, onFile []gate.Rule) (overridden, kept []gate.Rule) {
	for _, r := range onFile {
		if p.Overrides(opt, r) {
			overridden = append(overridden, r)
		} else {
			kept = append(kept, r)
		}
	}
	return overridden, kept
}

func liftedWithin(global, opt gate.Rule) bool {
	both := opt
	both.StdinOnly = global.StdinOnly || opt.StdinOnly
	if cmd := global.Tokens[0]; cmd.Kind == gate.TokenLiteral && filepath.IsAbs(cmd.Text) {
		both.Tokens = append([]gate.RuleToken{cmd}, opt.Tokens[1:]...)
	}
	return slices.ContainsFunc(global.OverriddenBy, func(e gate.Rule) bool { return e.Covers(global) || e.Covers(both) })
}

func coveringRule(opt gate.Rule, need string, onFile []gate.Rule) *gate.Rule {
	for _, r := range onFile {
		partlyOverridden := slices.ContainsFunc(r.OverriddenBy, func(e gate.Rule) bool { return e.Overlaps(opt) })
		if !gate.Stricter(need, r.Action) && r.Covers(opt) && !partlyOverridden {
			return &r
		}
	}
	return nil
}
