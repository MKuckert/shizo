package main

import "slices"

type tierRule struct {
	rule
	tier string
}

var strictness = map[string]int{verbAllow: 0, verbAsk: 1, verbDeny: 2}

func assess(o option, onFile []tierRule) option {
	same := func(r tierRule) bool { return r.tier == "project" && r.key() == o.rule.key() }
	var notes []string
	replaces, need := false, strictness[o.rule.action]
	for _, r := range onFile {
		if same(r) && r.action != o.rule.action {
			replaces, need = true, max(need, strictness[r.action])
			notes = append(notes, "replaces: "+renderRule(r.rule))
		}
	}
	notes = append(notes, o.notes...)
	for _, verb := range []string{verbDeny, verbAsk} {
		label := map[string]string{verbDeny: "still denied: ", verbAsk: "still asked: "}[verb]
		for _, r := range onFile {
			if r.action != verb || replaces && same(r) {
				continue
			}
			if strictness[verb] >= need && covers(r.rule, o.rule) {
				o.covered = &r
				return o
			}
			if strictness[verb] > strictness[o.rule.action] && overlaps(r.rule, o.rule) {
				notes = append(notes, label+renderTokens(r.rule))
			}
		}
	}
	for _, r := range onFile {
		if need == 0 && r.action == verbAllow && covers(r.rule, o.rule) {
			o.covered = &r
			return o
		}
	}
	o.notes = slices.Compact(notes)
	return o
}

// ruleShape returns the words a rule fixes at the start, whether more may follow,
// and its HAS flag.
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

func covers(have, opt rule) bool {
	argv, open, flag := ruleShape(opt)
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
	return matchRule(argv, argv[0], false, have)
}

func overlaps(have, opt rule) bool {
	words, haveOpen, _ := ruleShape(have)
	argv, open, _ := ruleShape(opt)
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
