package main

import "strings"

const (
	modeANY   = "ANY"
	modeHAS   = "HAS"
	modeExact = "exact"
)

type option struct {
	rule    rule
	mode    string
	flag    string
	notes   []string
	covered *tierRule
}

func (o option) line() string { return renderRule(o.rule) }

func ruleOptions(action, cmd string, argv []string) []option {
	words := append([]string{cmd}, argv[1:]...)
	fits := 0
	for fits < len(words) {
		if _, ok := quoteLiteral(words[fits]); !ok {
			break
		}
		fits++
	}

	var out []option
	for n := fits; n > 0; n-- {
		o := option{mode: modeANY, rule: newRule(action, words[:n], ruleToken{kind: tokANY})}
		if n == 1 {
			o.notes = []string{"any use of " + cmd}
		}
		out = append(out, o)
	}
	if action != verbAllow {
		out = append(out, flagOptions(action, words, fits)...)
	}
	if fits == len(words) {
		out = append(out, option{mode: modeExact, rule: newRule(action, words)})
	}
	return out
}

func flagOptions(action string, words []string, fits int) []option {
	var out []option
	seen := map[string]bool{}
	for i, w := range words[1:] {
		for _, flag := range flagSpellings(w) {
			if _, ok := quoteLiteral(flag); !ok || seen[flag] {
				continue
			}
			seen[flag] = true
			for n := min(i+1, fits); n > 0; n-- {
				out = append(out, option{mode: modeHAS, flag: flag,
					rule: newRule(action, words[:n], ruleToken{kind: tokHAS}, ruleToken{text: flag})})
			}
		}
	}
	return out
}

func flagSpellings(w string) []string {
	base, _, hasValue := strings.Cut(w, "=")
	if len(base) < 2 || base[0] != '-' || base == "--" {
		return nil
	}
	out := []string{base}
	if hasValue {
		out = append(out, w)
	}
	if base[1] != '-' && len(base) > 2 {
		for _, c := range base[1:] {
			if c < 0x80 && c != '-' {
				out = append(out, "-"+string(c))
			}
		}
	}
	return out
}
