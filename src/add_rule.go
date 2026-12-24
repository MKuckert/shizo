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
	}
	if fits == len(words) {
		out = append(out, option{mode: modeExact, rule: newRule(action, words)})
	}
	return out
}

func newRule(action string, words []string, rest ...ruleToken) rule {
	r := rule{action: action}
	for _, w := range words {
		r.tokens = append(r.tokens, ruleToken{text: w})
	}
	r.tokens = append(r.tokens, rest...)
	return r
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

func quoteLiteral(s string) (word string, ok bool) {
	if !printable(strings.ReplaceAll(s, "\t", " ")) {
		return "", false
	}
	bare := func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_@%+=:,./-", c)
	}
	switch {
	case s != "" && strings.TrimFunc(s, bare) == "" && !isKeyword(s):
		word = s
	case !strings.Contains(s, "'"):
		word = "'" + s + "'"
	default:
		word = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(s) + `"`
	}
	toks, err := parseRuleWords("allow x " + word)
	return word, err == nil && len(toks) == 3 && toks[2].kind == tokLiteral && toks[2].text == s
}

func isKeyword(s string) bool {
	toks, err := parseRuleWords("allow " + s)
	return err != nil || len(toks) != 2 || toks[1].kind != tokLiteral
}

func renderRule(r rule) string { return r.action + " " + renderTokens(r) }

func renderTokens(r rule) string {
	var parts []string
	if r.stdinOnly {
		parts = append(parts, "STDIN")
	}
	for _, t := range r.tokens {
		switch t.kind {
		case tokANY:
			parts = append(parts, "ANY")
		case tokHAS:
			parts = append(parts, "HAS")
		default:
			word, _ := quoteLiteral(t.text)
			if word == "" {
				word = "'" + t.text + "'"
			}
			parts = append(parts, word)
		}
	}
	return strings.Join(parts, " ")
}
