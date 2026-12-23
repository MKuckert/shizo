package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The pure half of `shizo edit --merge` (docs/RULES.md "Attestation"): merging a
// draft into a tier's text and pairing the diff. Reading, confirming, writing,
// and attesting are in edit_merge.go.

// ruleLine is one allow/ask/deny line, kept as text so it can be edited in place.
type ruleLine struct {
	text string      // the whole line without its "\n"
	off  int         // where the rule starts; token offsets count from here
	toks []ruleToken // verb and reason clause included
	rule rule
}

// parseRuleLine reads a non-blank, non-comment line. An error means it is not a
// well-formed allow/ask/deny rule.
func parseRuleLine(line string) (ruleLine, error) {
	trimmed := strings.TrimSpace(line)
	toks, err := parseRuleWords(trimmed)
	if err != nil {
		return ruleLine{}, fmt.Errorf("malformed rule line: %s (%w)", trimmed, err)
	}
	if !startsRule(toks) {
		return ruleLine{}, errors.New("not an allow, ask, or deny rule: " + trimmed)
	}
	r, reason, ok := buildRule(toks[0].text, toks[1:], trimmed)
	if !ok {
		return ruleLine{}, errors.New(reason)
	}
	return ruleLine{text: line, off: strings.Index(line, trimmed), toks: toks, rule: r}, nil
}

// key identifies a rule apart from its verb and reason: the STDIN marker plus
// all tokens, however they are spaced or quoted.
func (l ruleLine) key() string {
	r := l.rule
	r.action, r.reason = "", ""
	return serializeRule(r)
}

// source is the rule as written, without indentation and trailing comment.
func (l ruleLine) source() string {
	return l.text[l.off : l.off+l.toks[len(l.toks)-1].end]
}

// comment is the trailing comment, "" when there is none.
func (l ruleLine) comment() string {
	return strings.TrimLeft(l.text[l.off+l.toks[len(l.toks)-1].end:], " \t\r")
}

// with returns the line with another verb and reason; everything else on it
// stays. from is the line whose spelling of the reason is used.
func (l ruleLine) with(action, reason string, from ruleLine) string {
	t := l.text
	splice := func(start, end int, s string) { t = t[:l.off+start] + s + t[l.off+end:] }
	last := l.toks[len(l.toks)-1] // the reason's text, if there is one
	if reason != l.rule.reason {  // back to front, so the offsets hold
		word := from.toks[len(from.toks)-1]
		quoted := from.text[from.off+word.pos : from.off+word.end]
		switch {
		case reason == "":
			splice(l.toks[len(l.toks)-3].end, last.end, "")
		case l.rule.reason == "":
			splice(last.end, last.end, " reason "+quoted)
		default:
			splice(last.pos, last.end, quoted)
		}
	}
	if action != l.rule.action {
		splice(l.toks[0].pos, l.toks[0].end, action)
	}
	return t
}

// parseDraft reads the rules of a draft, each once. Anything but a rule, a
// comment, or a blank line rejects it as a whole.
func parseDraft(draft string) ([]ruleLine, error) {
	var out []ruleLine
	index := map[string]int{}
	for i, line := range strings.Split(draft, "\n") {
		if skipLine(line) {
			continue
		}
		l, err := parseRuleLine(line)
		if err != nil {
			return nil, fmt.Errorf("draft line %d: %w", i+1, err)
		}
		// The parser drops a NUL, so the diff could not show it; nothing else
		// unprintable has a use in a rule either.
		if !printable(strings.ReplaceAll(l.source(), "\t", " ")) {
			return nil, fmt.Errorf("draft line %d: a rule must not contain control or invisible characters: %s", i+1, l.source())
		}
		at, seen := index[l.key()]
		if !seen {
			index[l.key()] = len(out)
			out = append(out, l)
			continue
		}
		first := out[at].rule
		if first.action != l.rule.action {
			return nil, fmt.Errorf("draft line %d: the draft gives this rule two verbs, %s and %s: %s", i+1, first.action, l.rule.action, l.source())
		}
		if first.reason != "" && l.rule.reason != "" && first.reason != l.rule.reason {
			return nil, fmt.Errorf("draft line %d: the draft gives this rule two reasons: %s", i+1, l.source())
		}
		if first.reason == "" && l.rule.reason != "" {
			out[at] = l
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the draft holds no rules")
	}
	return out, nil
}

func skipLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

// mergeRules merges a draft's rules into a tier's text: a known rule gets the
// draft's verb and reason in place, a new one is appended. Lines it cannot read
// stay as they are, for validateFile to report.
func mergeRules(tier, draft string) (string, error) {
	rules, err := parseDraft(draft)
	if err != nil {
		return "", err
	}
	lines := strings.Split(tier, "\n")
	parsed := map[int]ruleLine{}
	known := map[string][]int{}
	for i, line := range lines {
		if skipLine(line) {
			continue
		}
		if l, err := parseRuleLine(line); err == nil {
			parsed[i] = l
			known[l.key()] = append(known[l.key()], i)
		}
	}

	dropped := map[int]bool{}
	var added []string
	for _, d := range rules {
		at := known[d.key()]
		if len(at) == 0 {
			// The loader trims a line, which would cut a final escaped space.
			if got, err := parseRuleLine(d.source()); err != nil || got.key() != d.key() {
				return "", errors.New("cannot add this rule as written, quote its last argument: " + d.source())
			}
			added = append(added, d.source())
			continue
		}
		have := make([]ruleLine, len(at))
		for i, n := range at {
			have[i] = parsed[n]
		}
		settled, err := settleLines(have, d)
		if err != nil {
			return "", err
		}
		for i, text := range settled {
			lines[at[i]] = text
			dropped[at[i]] = text == ""
		}
	}

	kept := lines[:0]
	for i, line := range lines {
		if !dropped[i] {
			kept = append(kept, line)
		}
	}
	out := strings.Join(kept, "\n")
	eol := "\n"
	if strings.Contains(tier, "\r\n") {
		eol = "\r\n"
	}
	if len(added) > 0 && out != "" && !strings.HasSuffix(out, "\n") {
		out += eol
	}
	for _, a := range added {
		out += a + eol
	}
	return out, nil
}

// settleLines gives a tier's lines of one rule the draft's verb and reason and
// returns their new text, "" for a line to delete. A line that already says it
// is left alone. Lines that end up equal collapse into one, preferably one that
// had the verb; so does one without a reason beside one that has it. The
// trailing comment of a deleted line stays.
func settleLines(have []ruleLine, d ruleLine) ([]string, error) {
	out := make([]string, len(have))
	reasons := make([]string, len(have))
	changed, anyReason := false, false
	for i, l := range have {
		out[i] = l.text
		if d.rule.action != verbAllow {
			reasons[i] = l.rule.reason
			if d.rule.reason != "" {
				reasons[i] = d.rule.reason
			}
		}
		changed = changed || l.rule.action != d.rule.action || l.rule.reason != reasons[i]
		anyReason = anyReason || reasons[i] != ""
	}
	if !changed {
		return out, nil
	}

	keep := map[string]int{}
	for i, l := range have {
		if reasons[i] == "" && anyReason {
			continue
		}
		k, ok := keep[reasons[i]]
		if !ok || (have[k].rule.action != d.rule.action && l.rule.action == d.rule.action) {
			keep[reasons[i]] = i
		}
	}
	for i, l := range have {
		if k, ok := keep[reasons[i]]; ok && k == i {
			out[i] = l.with(d.rule.action, reasons[i], d)
			// A final backslash is literal, but escapes what is put after it.
			got, err := parseRuleLine(out[i])
			if err != nil || got.key() != d.key() || got.rule.action != d.rule.action || got.rule.reason != reasons[i] {
				return nil, errors.New("cannot change this rule in place, use plain `shizo edit`: " + l.source())
			}
			continue
		}
		out[i] = ""
		if c := l.comment(); c != "" {
			out[i] = l.text[:l.off] + c
		}
	}
	return out, nil
}

// pairLines reorders diff lines so that a rule whose verb or reason changed
// shows its old lines directly above its new ones. The canonical form sorts by
// verb, which separates them.
func pairLines(lines []string) []string {
	type pair struct{ old, new []string }
	pairs := map[string]*pair{}
	for _, l := range lines {
		key, ok := canonicalKey(l[2:])
		if !ok {
			continue
		}
		p := pairs[key]
		if p == nil {
			p = &pair{}
			pairs[key] = p
		}
		if strings.HasPrefix(l, "- ") {
			p.old = append(p.old, l)
		} else {
			p.new = append(p.new, l)
		}
	}
	var out []string
	for _, l := range lines {
		key, ok := canonicalKey(l[2:])
		if !ok {
			out = append(out, l)
			continue
		}
		p := pairs[key]
		out = append(append(out, p.old...), p.new...)
		p.old, p.new = nil, nil // printed at its first line
	}
	return out
}

// canonicalKey is a canonical rule line (serializeRule) without its verb and
// reason; ok is false for a directive. A bare `reason` is the clause, a quoted
// one an argument.
func canonicalKey(line string) (key string, ok bool) {
	verb, rest, _ := strings.Cut(line, " ")
	if verb != verbAllow && verb != verbAsk && verb != verbDeny {
		return "", false
	}
	for i := 0; i < len(rest); {
		if q, err := strconv.QuotedPrefix(rest[i:]); err == nil {
			i += len(q)
		} else if strings.HasPrefix(rest[i:], "reason ") {
			return strings.TrimSuffix(rest[:i], " "), true
		} else {
			i++
		}
	}
	return rest, true
}
