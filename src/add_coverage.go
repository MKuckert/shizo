package main

import (
	"path/filepath"
	"slices"

	"shizo/src/gate"
)

type tierRule struct {
	gate.Rule
	tier        string
	overridable bool
}

func assess(o option, onFile []tierRule) option {
	replaced, kept := splitReplaced(o.rule, onFile)
	var notes []string
	need := gate.Strictness[o.rule.Action]
	for _, r := range replaced {
		need = max(need, gate.Strictness[r.Action])
		notes = append(notes, "replaces: "+gate.RenderRule(r.Rule))
	}
	overridden, kept := splitOverridden(o.rule, kept)
	for _, r := range overridden {
		if !slices.ContainsFunc(r.OverriddenBy, func(e gate.Rule) bool { return gate.Covers(e, o.rule) }) {
			need = max(need, gate.Strictness[r.Action])
		}
		notes = append(notes, gate.OverrideNote(r.Rule))
	}
	if o.covered = coveringRule(o.rule, need, kept); o.covered != nil {
		return o
	}
	notes = append(notes, o.notes...)
	for _, verb := range []string{gate.VerbDeny, gate.VerbAsk} {
		label := map[string]string{gate.VerbDeny: "still denied: ", gate.VerbAsk: "still asked: "}[verb]
		for _, r := range kept {
			if r.Action == verb && gate.Strictness[verb] > gate.Strictness[o.rule.Action] && overlaps(r.Rule, o.rule) && !liftedWithin(r.Rule, o.rule) {
				notes = append(notes, label+gate.RenderTokens(r.Rule))
			}
		}
	}
	o.notes = slices.Compact(notes)
	return o
}

func splitReplaced(opt gate.Rule, onFile []tierRule) (replaced, kept []tierRule) {
	for _, r := range onFile {
		if r.tier != "project" || r.Key() != opt.Key() {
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

func splitOverridden(opt gate.Rule, onFile []tierRule) (overridden, kept []tierRule) {
	for _, r := range onFile {
		if r.overridable && gate.Overrides(opt, r.Rule) {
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
	if cmd := global.Tokens[0]; cmd.Kind == gate.TokLiteral && filepath.IsAbs(cmd.Text) {
		both.Tokens = append([]gate.RuleToken{cmd}, opt.Tokens[1:]...)
	}
	return slices.ContainsFunc(global.OverriddenBy, func(e gate.Rule) bool { return gate.Covers(e, global) || gate.Covers(e, both) })
}

func coveringRule(opt gate.Rule, need int, onFile []tierRule) *tierRule {
	for _, verb := range gate.VerbsByPrecedence {
		for _, r := range onFile {
			partlyOverridden := slices.ContainsFunc(r.OverriddenBy, func(e gate.Rule) bool { return overlaps(e, opt) })
			if r.Action == verb && gate.Strictness[verb] >= need && gate.Covers(r.Rule, opt) && !partlyOverridden {
				return &r
			}
		}
	}
	return nil
}

func overlaps(have, opt gate.Rule) bool {
	words, haveOpen, _ := gate.RuleShape(have)
	argv, open, _ := gate.RuleShape(opt)
	if len(argv) == 0 {
		tailMayReachCommand := len(words) < len(opt.Tokens)
		return haveOpen || tailMayReachCommand || gate.MatchRule(words, words[0], true, opt)
	}
	resolved := argv[0]
	if len(words) > 0 && gate.MatchCmdToken(resolved, words[0]) {
		resolved = words[0]
	}
	if len(words) > 0 && !gate.MatchCmdToken(words[0], resolved) {
		return false
	}
	switch {
	case !open:
		return gate.MatchRule(argv, resolved, true, have)
	case !haveOpen:
		return gate.MatchRule(words, resolved, true, opt)
	}
	for i := range min(len(words), len(argv)) {
		if !gate.MatchTok(i, words[i], argv[i], resolved) {
			return false
		}
	}
	return true
}
