package gate

import (
	"path/filepath"
	"slices"
	"strings"
)

type TokKind string

const (
	TokLiteral TokKind = ""
	TokANY     TokKind = "ANY"
	TokHAS     TokKind = "HAS"
	tokSTDIN   TokKind = "STDIN"
	tokREASON  TokKind = "reason"
)

type RuleToken struct {
	Text   string
	Kind   TokKind
	quoted bool
	Pos    int
	End    int
}

const (
	VerbAllow = "allow"
	VerbAsk   = "ask"
	VerbDeny  = "deny"
)

var VerbsByPrecedence = []string{VerbDeny, VerbAsk, VerbAllow}

type Rule struct {
	Action    string
	Tokens    []RuleToken
	Raw       string
	Text      string
	Reason    string
	StdinOnly bool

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
		parts = append(parts, string(tokSTDIN))
	}
	for _, t := range r.Tokens {
		if t.Kind == TokLiteral {
			parts = append(parts, quote(t.Text))
		} else {
			parts = append(parts, string(t.Kind))
		}
	}
	return strings.Join(parts, " ")
}

func (r Rule) Split() (head, rest []RuleToken) {
	i := slices.IndexFunc(r.Tokens, func(t RuleToken) bool { return t.Kind != TokLiteral })
	if i < 0 {
		i = len(r.Tokens)
	}
	return r.Tokens[:i], r.Tokens[i:]
}

func MatchCmdToken(tok, resolved string) bool {
	if strings.ContainsRune(tok, '/') {
		return tok == resolved
	}
	return tok == filepath.Base(resolved)
}

func MatchTok(i int, tok, argv, resolved string) bool {
	if i == 0 {
		return MatchCmdToken(tok, resolved)
	}
	return tok == argv
}

func MatchRule(argv []string, resolved string, stdinFed bool, r Rule) bool {
	head, rest := r.Split()
	if r.StdinOnly && !stdinFed || len(argv) < len(head) {
		return false
	}
	for i, t := range head {
		if !MatchTok(i, t.Text, argv[i], resolved) {
			return false
		}
	}
	argv = argv[len(head):]
	switch {
	case len(rest) == 0:
		return len(argv) == 0
	case rest[0].Kind == TokHAS:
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
