package main

import (
	"path/filepath"
	"strings"
)

type tokKind int

const (
	tokLiteral tokKind = iota
	tokANY
	tokHAS
	tokSTDIN
	tokREASON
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

type rule struct {
	action    string
	tokens    []ruleToken
	raw       string
	text      string
	reason    string
	stdinOnly bool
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

func matchPrefix(toks []ruleToken, argv []string, resolved string) bool {
	for i, t := range toks {
		if !matchTok(i, t.text, argv[i], resolved) {
			return false
		}
	}
	return true
}

func matchRule(argv []string, resolved string, stdinFed bool, r rule) bool {
	if r.stdinOnly && !stdinFed {
		return false
	}
	hasIdx, anyIdx := -1, -1
	for i, t := range r.tokens {
		switch t.kind {
		case tokHAS:
			hasIdx = i
		case tokANY:
			anyIdx = i
		}
	}

	switch {
	case hasIdx >= 0:
		prefix := r.tokens[:hasIdx]
		flag := r.tokens[hasIdx+1].text
		if len(argv) < len(prefix) {
			return false
		}
		if !matchPrefix(prefix, argv, resolved) {
			return false
		}
		return hasFlag(argv[len(prefix):], flag)

	case anyIdx >= 0:
		head := r.tokens[:anyIdx]
		tail := r.tokens[anyIdx+1:]
		if len(argv) < len(head)+len(tail) {
			return false
		}
		if !matchPrefix(head, argv, resolved) {
			return false
		}
		for i, t := range tail {
			if argv[len(argv)-len(tail)+i] != t.text {
				return false
			}
		}
		return true

	default:
		if len(argv) != len(r.tokens) {
			return false
		}
		return matchPrefix(r.tokens, argv, resolved)
	}
}

func hasFlag(rest []string, flag string) bool {
	if strings.IndexByte(flag, '=') >= 0 {
		for _, tok := range rest {
			if tok == flag || strings.HasPrefix(tok, flag+"=") ||
				(strings.HasSuffix(flag, "=") && strings.HasPrefix(tok, flag)) {
				return true
			}
		}
		return false
	}
	shortBundle := len(flag) == 2 && flag[0] == '-' && flag[1] != '-'
	for _, tok := range rest {
		base := tok
		if i := strings.IndexByte(tok, '='); i >= 0 {
			base = tok[:i]
		}
		if base == flag {
			return true
		}
		if shortBundle && len(base) >= 2 && base[0] == '-' && base[1] != '-' {
			if strings.IndexByte(base[1:], flag[1]) >= 0 {
				return true
			}
		}
	}
	return false
}
