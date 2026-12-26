package gate

import (
	"cmp"
	"strings"
)

func QuoteLiteral(s string) (word string, ok bool) {
	if !Printable(strings.ReplaceAll(s, "\t", " ")) {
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
	toks, err := ParseRuleWords("allow x " + word)
	return word, err == nil && len(toks) == 3 && toks[2].Kind == TokLiteral && toks[2].Text == s
}

func isKeyword(s string) bool {
	toks, err := ParseRuleWords("allow " + s)
	return err != nil || len(toks) != 2 || toks[1].Kind != TokLiteral
}

func RenderRule(r Rule) string { return r.Action + " " + RenderTokens(r) }

func RenderTokens(r Rule) string {
	return r.format(func(text string) string {
		word, _ := QuoteLiteral(text)
		return cmp.Or(word, "'"+text+"'")
	})
}
