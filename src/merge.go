package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"shizo/src/gate"
)

type ruleLine struct {
	text string
	off  int
	toks []gate.RuleToken
	rule gate.Rule
}

func parseRuleLine(line string) (ruleLine, error) {
	trimmed := strings.TrimSpace(line)
	toks, err := gate.ParseRuleWords(trimmed)
	if err != nil {
		return ruleLine{}, fmt.Errorf("malformed rule line: %s (%w)", trimmed, err)
	}
	if !gate.StartsRule(toks) {
		return ruleLine{}, errors.New("not an allow, ask, or deny rule: " + trimmed)
	}
	r, err := gate.BuildRule(toks[0].Text, toks[1:], trimmed)
	return ruleLine{text: line, off: strings.Index(line, trimmed), toks: toks, rule: r}, err
}

func (l ruleLine) end() int { return l.off + l.toks[len(l.toks)-1].End }

func (l ruleLine) source() string { return l.text[l.off:l.end()] }

func (l ruleLine) comment() string { return strings.TrimLeft(l.text[l.end():], " \t\r") }

func (l ruleLine) with(reason string, d ruleLine) (string, error) {
	t := l.text
	splice := func(start, end int, s string) { t = t[:l.off+start] + s + t[l.off+end:] }
	verb, last, reasonWord := l.toks[0], l.toks[len(l.toks)-1], d.toks[len(d.toks)-1]
	quoted := d.text[d.off+reasonWord.Pos : d.off+reasonWord.End]
	switch {
	case reason == l.rule.Reason:
	case reason == "":
		splice(l.toks[len(l.toks)-3].End, last.End, "")
	case l.rule.Reason == "":
		splice(last.End, last.End, " reason "+quoted)
	default:
		splice(last.Pos, last.End, quoted)
	}
	if l.rule.Action != d.rule.Action {
		splice(verb.Pos, verb.End, d.rule.Action)
	}

	got, err := parseRuleLine(t)
	if err != nil || got.rule.Key() != d.rule.Key() || got.rule.Action != d.rule.Action || got.rule.Reason != reason {
		return "", errors.New("cannot change this rule in place, use plain `shizo edit`: " + l.source())
	}
	return t, nil
}

func parseDraft(draft string) ([]ruleLine, error) {
	var out []ruleLine
	for i, line := range strings.Split(draft, "\n") {
		if gate.SkipLine(line) {
			continue
		}
		l, err := parseRuleLine(line)
		if err == nil {
			out, err = addToDraft(out, l)
		}
		if err != nil {
			return nil, fmt.Errorf("draft line %d: %w", i+1, err)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the draft holds no rules")
	}
	return out, nil
}

func addToDraft(rules []ruleLine, l ruleLine) ([]ruleLine, error) {
	if !gate.Printable(strings.ReplaceAll(l.source(), "\t", " ")) {
		return nil, errors.New("a rule must not contain control or invisible characters: " + l.source())
	}
	at := slices.IndexFunc(rules, func(r ruleLine) bool { return r.rule.Key() == l.rule.Key() })
	if at < 0 {
		return append(rules, l), nil
	}
	first := rules[at].rule
	switch {
	case first.Action != l.rule.Action:
		return nil, fmt.Errorf("the draft gives this rule two verbs, %s and %s: %s", first.Action, l.rule.Action, l.source())
	case l.rule.Reason == "" || l.rule.Reason == first.Reason:
	case first.Reason != "":
		return nil, errors.New("the draft gives this rule two reasons: " + l.source())
	default:
		rules[at] = l
	}
	return rules, nil
}

func mergeRules(tier, draft string) (string, error) {
	rules, err := parseDraft(draft)
	if err != nil {
		return "", err
	}
	lines := strings.Split(tier, "\n")
	known := linesByRule(lines)
	dropped := map[int]bool{}
	added := ""
	eol := "\n"
	if strings.Contains(tier, "\r\n") {
		eol = "\r\n"
	}
	for _, d := range rules {
		settled, err := settleLines(known[d.rule.Key()], d)
		if err != nil {
			return "", err
		}
		for i, text := range settled {
			lines[i], dropped[i] = text, text == ""
		}
		if len(known[d.rule.Key()]) > 0 {
			continue
		}
		if got, err := parseRuleLine(d.source()); err != nil || got.rule.Key() != d.rule.Key() {
			return "", errors.New("cannot add this rule as written, quote its last argument: " + d.source())
		}
		added += d.source() + eol
	}

	var kept []string
	for i, line := range lines {
		if !dropped[i] {
			kept = append(kept, line)
		}
	}
	out := strings.Join(kept, "\n")
	if added != "" && out != "" && !strings.HasSuffix(out, "\n") {
		out += eol
	}
	return out + added, nil
}

func linesByRule(lines []string) map[string]map[int]ruleLine {
	out := map[string]map[int]ruleLine{}
	for i, line := range lines {
		if gate.SkipLine(line) {
			continue
		}
		if l, err := parseRuleLine(line); err == nil {
			key := l.rule.Key()
			if out[key] == nil {
				out[key] = map[int]ruleLine{}
			}
			out[key][i] = l
		}
	}
	return out
}

func settleLines(have map[int]ruleLine, d ruleLine) (map[int]string, error) {
	reason := func(l ruleLine) string {
		if d.rule.Action == gate.VerbAllow {
			return ""
		}
		return cmp.Or(d.rule.Reason, l.rule.Reason)
	}
	hasVerb := func(l ruleLine) bool { return l.rule.Action == d.rule.Action }

	changed := false
	keep := map[string]int{}
	order := slices.Sorted(maps.Keys(have))
	for _, i := range order {
		l := have[i]
		changed = changed || !hasVerb(l) || l.rule.Reason != reason(l)
		if k, ok := keep[reason(l)]; !ok || !hasVerb(have[k]) && hasVerb(l) {
			keep[reason(l)] = i
		}
	}
	if !changed {
		return nil, nil
	}
	if len(keep) > 1 {
		delete(keep, "")
	}

	out := map[int]string{}
	for _, i := range order {
		l := have[i]
		if k, ok := keep[reason(l)]; ok && k == i {
			text, err := l.with(reason(l), d)
			if err != nil {
				return nil, err
			}
			out[i] = text
		} else if c := l.comment(); c != "" {
			out[i] = l.text[:l.off] + c
		} else {
			out[i] = ""
		}
	}
	return out, nil
}

var canonicalRule = regexp.MustCompile(`^(?:allow|ask|deny) ((?:"(?:[^"\\]|\\.)*"|[^"])*?)(?: reason "(?:[^"\\]|\\.)*")?$`)

func pairLines(lines []string) []string {
	type placed struct {
		line string
		at   int
	}
	first := map[string]int{}
	var out []placed
	for i, l := range lines {
		at := i
		if m := canonicalRule.FindStringSubmatch(l[2:]); m != nil {
			if f, seen := first[m[1]]; seen {
				at = f
			} else {
				first[m[1]] = i
			}
		}
		out = append(out, placed{l, at})
	}
	slices.SortStableFunc(out, func(a, b placed) int {
		return cmp.Or(a.at-b.at, strings.Compare(b.line[:1], a.line[:1]))
	})
	var paired []string
	for _, p := range out {
		paired = append(paired, p.line)
	}
	return paired
}
