package main

import (
	"path/filepath"
	"slices"
	"strings"
)

type tokKind string

const (
	tokLiteral tokKind = ""
	tokANY     tokKind = "ANY"
	tokHAS     tokKind = "HAS"
	tokSTDIN   tokKind = "STDIN"
	tokREASON  tokKind = "reason"
)

type ruleToken struct {
	text   string
	kind   tokKind
	quoted bool
	pos    int
	end    int
}

const (
	verbAllow = "allow"
	verbAsk   = "ask"
	verbDeny  = "deny"
)

var verbsByPrecedence = []string{verbDeny, verbAsk, verbAllow}

type rule struct {
	action    string
	tokens    []ruleToken
	raw       string
	text      string
	reason    string
	stdinOnly bool

	overriddenBy []rule
}

func newRule(action string, words []string, rest ...ruleToken) rule {
	r := rule{action: action}
	for _, w := range words {
		r.tokens = append(r.tokens, ruleToken{text: w})
	}
	r.tokens = append(r.tokens, rest...)
	return r
}

func (r rule) format(quote func(string) string) string {
	var parts []string
	if r.stdinOnly {
		parts = append(parts, string(tokSTDIN))
	}
	for _, t := range r.tokens {
		if t.kind == tokLiteral {
			parts = append(parts, quote(t.text))
		} else {
			parts = append(parts, string(t.kind))
		}
	}
	return strings.Join(parts, " ")
}

func (r rule) split() (head, rest []ruleToken) {
	i := slices.IndexFunc(r.tokens, func(t ruleToken) bool { return t.kind != tokLiteral })
	if i < 0 {
		i = len(r.tokens)
	}
	return r.tokens[:i], r.tokens[i:]
}

func matchCmdToken(tok, resolved string) bool {
	if strings.ContainsRune(tok, '/') {
		return tok == resolved
	}
	return tok == filepath.Base(resolved)
}

func matchTok(i int, tok, argv, resolved string) bool {
	if i == 0 {
		return matchCmdToken(tok, resolved)
	}
	return tok == argv
}

func matchRule(argv []string, resolved string, stdinFed bool, r rule) bool {
	head, rest := r.split()
	if r.stdinOnly && !stdinFed || len(argv) < len(head) {
		return false
	}
	for i, t := range head {
		if !matchTok(i, t.text, argv[i], resolved) {
			return false
		}
	}
	argv = argv[len(head):]
	switch {
	case len(rest) == 0:
		return len(argv) == 0
	case rest[0].kind == tokHAS:
		return hasFlag(argv, rest[1].text)
	}
	tail := rest[1:]
	return len(argv) >= len(tail) &&
		slices.EqualFunc(argv[len(argv)-len(tail):], tail, func(a string, t ruleToken) bool { return a == t.text })
}

func hasFlag(rest []string, flag string) bool {
	return slices.ContainsFunc(rest, func(tok string) bool { return isFlag(tok, flag) })
}

func isFlag(tok, flag string) bool {
	if strings.Contains(flag, "=") {
		return tok == flag || strings.HasPrefix(tok, flag+"=") ||
			strings.HasSuffix(flag, "=") && strings.HasPrefix(tok, flag)
	}
	base, _, _ := strings.Cut(tok, "=")
	return base == flag || isShort(flag) && len(flag) == 2 && isShort(base) && strings.Contains(base[1:], flag[1:])
}

func isShort(flag string) bool {
	return len(flag) >= 2 && flag[0] == '-' && flag[1] != '-'
}
