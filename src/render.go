package main

import (
	"cmp"
	"strings"
)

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
	return r.format(func(text string) string {
		word, _ := quoteLiteral(text)
		return cmp.Or(word, "'"+text+"'")
	})
}
