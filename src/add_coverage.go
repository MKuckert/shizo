package main

import (
	"path/filepath"
	"slices"
)

type tierRule struct {
	rule
	tier        string
	overridable bool
}

func assess(o option, onFile []tierRule) option {
	replaced, kept := splitReplaced(o.rule, onFile)
	var notes []string
	need := strictness[o.rule.action]
	for _, r := range replaced {
		need = max(need, strictness[r.action])
		notes = append(notes, "replaces: "+renderRule(r.rule))
	}
	overridden, kept := splitOverridden(o.rule, kept)
	for _, r := range overridden {
		if !slices.ContainsFunc(r.overriddenBy, func(e rule) bool { return covers(e, o.rule) }) {
			need = max(need, strictness[r.action])
		}
		notes = append(notes, overrideNote(r.rule))
	}
	if o.covered = coveringRule(o.rule, need, kept); o.covered != nil {
		return o
	}
	notes = append(notes, o.notes...)
	for _, verb := range []string{verbDeny, verbAsk} {
		label := map[string]string{verbDeny: "still denied: ", verbAsk: "still asked: "}[verb]
		for _, r := range kept {
			if r.action == verb && strictness[verb] > strictness[o.rule.action] && overlaps(r.rule, o.rule) && !liftedWithin(r.rule, o.rule) {
				notes = append(notes, label+renderTokens(r.rule))
			}
		}
	}
	o.notes = slices.Compact(notes)
	return o
}

func splitReplaced(opt rule, onFile []tierRule) (replaced, kept []tierRule) {
	for _, r := range onFile {
		if r.tier != "project" || r.key() != opt.key() {
			kept = append(kept, r)
		} else if r.action != opt.action {
			replaced = append(replaced, r)
		}
	}
	if len(replaced) == 0 {
		return nil, onFile
	}
	return replaced, kept
}

func splitOverridden(opt rule, onFile []tierRule) (overridden, kept []tierRule) {
	for _, r := range onFile {
		if r.overridable && overrides(opt, r.rule) {
			overridden = append(overridden, r)
		} else {
			kept = append(kept, r)
		}
	}
	return overridden, kept
}

func liftedWithin(global, opt rule) bool {
	both := opt
	both.stdinOnly = global.stdinOnly || opt.stdinOnly
	if cmd := global.tokens[0]; cmd.kind == tokLiteral && filepath.IsAbs(cmd.text) {
		both.tokens = append([]ruleToken{cmd}, opt.tokens[1:]...)
	}
	return slices.ContainsFunc(global.overriddenBy, func(e rule) bool { return covers(e, global) || covers(e, both) })
}

func coveringRule(opt rule, need int, onFile []tierRule) *tierRule {
	for _, verb := range verbsByPrecedence {
		for _, r := range onFile {
			partlyOverridden := slices.ContainsFunc(r.overriddenBy, func(e rule) bool { return overlaps(e, opt) })
			if r.action == verb && strictness[verb] >= need && covers(r.rule, opt) && !partlyOverridden {
				return &r
			}
		}
	}
	return nil
}

func overlaps(have, opt rule) bool {
	words, haveOpen, _ := ruleShape(have)
	argv, open, _ := ruleShape(opt)
	if len(argv) == 0 {
		tailMayReachCommand := len(words) < len(opt.tokens)
		return haveOpen || tailMayReachCommand || matchRule(words, words[0], true, opt)
	}
	resolved := argv[0]
	if len(words) > 0 && matchCmdToken(resolved, words[0]) {
		resolved = words[0]
	}
	if len(words) > 0 && !matchCmdToken(words[0], resolved) {
		return false
	}
	switch {
	case !open:
		return matchRule(argv, resolved, true, have)
	case !haveOpen:
		return matchRule(words, resolved, true, opt)
	}
	for i := range min(len(words), len(argv)) {
		if !matchTok(i, words[i], argv[i], resolved) {
			return false
		}
	}
	return true
}
