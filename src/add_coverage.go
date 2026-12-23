package main

import "slices"

// Which options of `shizo add` would change a decision (docs/RULES.md "Adding
// one rule"). Pure. An option is hidden only if one existing rule provably
// decides every command it matches at least as strictly; anything else is shown.

// tierRule is a rule on file and the tier it is in.
type tierRule struct {
	rule
	tier string // "global" or "project"
}

// strictness orders the verbs the way decide does: the strictest match wins.
var strictness = map[string]int{verbAllow: 0, verbAsk: 1, verbDeny: 2}

// assess fills in what the rules on file mean for o: the rule that covers it, or
// notes on what adding it replaces and what stays stricter.
func assess(o option, onFile []tierRule) option {
	key := ruleLine{rule: o.rule}.key()
	same := func(r tierRule) bool {
		return r.tier == "project" && ruleLine{rule: r.rule}.key() == key
	}
	var notes []string
	// `edit --merge` changes the verb of the same project rule in place. That
	// takes the old verb away, so only a rule at least as strict as both hides it.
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

// ruleShape returns a rule's words up to ANY or HAS. open says that there is one
// of them, and flag is what HAS looks for.
func ruleShape(r rule) (words []string, open bool, flag string) {
	for i, t := range r.tokens {
		switch t.kind {
		case tokANY:
			return words, true, ""
		case tokHAS:
			return words, true, r.tokens[i+1].text
		}
		words = append(words, t.text)
	}
	return words, false, ""
}

// covers reports whether have matches every command that opt, a rule `shizo add`
// built, can match. It asks matchRule about the shortest one, which settles the
// others: more arguments never undo a prefix, a trailing ANY, or a found flag.
// Passing opt's command word as the resolved path makes an absolute path in have
// cover only the same path, and a bare name every path with that basename.
// opt never needs stdin, so a STDIN rule does not cover it.
func covers(have, opt rule) bool {
	argv, open, flag := ruleShape(opt)
	last := have.tokens[len(have.tokens)-1].kind
	words, haveOpen, haveFlag := ruleShape(have)
	switch {
	case haveFlag != "":
		// What finds the flag itself finds everything `HAS flag` finds.
		if flag != "" {
			argv = append(argv, flag)
		}
	case last == tokANY:
	case open:
		return false // have fixes how the command ends, opt does not
	case haveOpen && len(words) == 0 && len(have.tokens) > len(argv):
		return false // its words after ANY would meet the command as typed
	}
	return matchRule(argv, argv[0], false, have)
}

// overlaps reports whether some command matches both rules. opt is a rule
// `shizo add` built.
func overlaps(have, opt rule) bool {
	words, haveOpen, _ := ruleShape(have)
	argv, open, _ := ruleShape(opt)
	resolved := argv[0]
	if len(words) > 0 && matchCmdToken(resolved, words[0]) {
		resolved = words[0] // have names one path of opt's bare name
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
	// Whatever a flag or the words after ANY ask for can still follow.
	for i := range min(len(words), len(argv)) {
		if !matchTok(i, words[i], argv[i], resolved) {
			return false
		}
	}
	return true
}
