package gate

import (
	"path/filepath"
	"slices"
	"strings"
)

type TokenKind string

const (
	TokenLiteral TokenKind = ""
	TokenANY     TokenKind = "ANY"
	TokenHAS     TokenKind = "HAS"
	tokenSTDIN   TokenKind = "STDIN"
	tokenREASON  TokenKind = "reason"
)

type RuleToken struct {
	Text   string
	Kind   TokenKind
	quoted bool
	Pos    int
	End    int
}

const (
	VerbAllow = "allow"
	VerbAsk   = "ask"
	VerbDeny  = "deny"
)

var verbsByPrecedence = []string{VerbDeny, VerbAsk, VerbAllow}

type Rules map[string][]Rule

func (rs Rules) ByPrecedence() []Rule {
	return slices.Concat(rs[VerbDeny], rs[VerbAsk], rs[VerbAllow])
}

type Rule struct {
	Action    string
	Tokens    []RuleToken
	Raw       string
	Text      string
	Reason    string
	StdinOnly bool
	Project   bool

	OverriddenBy []Rule
}

func NewRule(action string, words []string, rest ...RuleToken) Rule {
	r := Rule{Action: action}
	for _, w := range words {
		r.Tokens = append(r.Tokens, RuleToken{Text: w})
	}
	r.Tokens = append(r.Tokens, rest...)
	return r
}

func (r Rule) format(quote func(string) string) string {
	var parts []string
	if r.StdinOnly {
		parts = append(parts, string(tokenSTDIN))
	}
	for _, t := range r.Tokens {
		if t.Kind == TokenLiteral {
			parts = append(parts, quote(t.Text))
		} else {
			parts = append(parts, string(t.Kind))
		}
	}
	return strings.Join(parts, " ")
}

func (r Rule) split() (head, rest []RuleToken) {
	i := slices.IndexFunc(r.Tokens, func(t RuleToken) bool { return t.Kind != TokenLiteral })
	if i < 0 {
		i = len(r.Tokens)
	}
	return r.Tokens[:i], r.Tokens[i:]
}

func matchCommand(tok, resolved string) bool {
	if strings.ContainsRune(tok, '/') {
		return tok == resolved
	}
	return tok == filepath.Base(resolved)
}

func matchToken(i int, tok, argv, resolved string) bool {
	if i == 0 {
		return matchCommand(tok, resolved)
	}
	return tok == argv
}

func matchRule(argv []string, resolved string, stdinFed bool, r Rule) bool {
	head, rest := r.split()
	if r.StdinOnly && !stdinFed || len(argv) < len(head) {
		return false
	}
	for i, t := range head {
		if !matchToken(i, t.Text, argv[i], resolved) {
			return false
		}
	}
	argv = argv[len(head):]
	switch {
	case len(rest) == 0:
		return len(argv) == 0
	case rest[0].Kind == TokenHAS:
		return hasFlag(argv, rest[1].Text)
	}
	tail := rest[1:]
	return len(argv) >= len(tail) &&
		slices.EqualFunc(argv[len(argv)-len(tail):], tail, func(a string, t RuleToken) bool { return a == t.Text })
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
