package gate

import "testing"

func TestQuoteLiteral(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"status", "status"},
		{"--a=b,c@d:e/f.g%h+i_j", "--a=b,c@d:e/f.g%h+i_j"},
		{"AZaz09", "AZaz09"},
		{"", "''"},
		{"a b", "'a b'"},
		{"trailing ", "'trailing '"},
		{`back\`, `'back\'`},
		{`it's $x "q" \ ` + "`", `"it's \$x \"q\" \\ ` + "\\`" + `"`},
		{"#x", "'#x'"},
		{"~/x", "'~/x'"},
		{"{a,b}", "'{a,b}'"},
		{"*.go", "'*.go'"},
		{"$HOME", "'$HOME'"},
		{"a\tb", "'a\tb'"},
		{"é日", "'é日'"},
		{"ANY", "'ANY'"}, {"HAS", "'HAS'"}, {"STDIN", "'STDIN'"}, {"reason", "'reason'"},
		{`reason'x'`, `"reason'x'"`},
	} {
		got, ok := QuoteLiteral(c.in)
		if !ok || got != c.want {
			t.Errorf("%q: %s %v, want %s", c.in, got, ok, c.want)
		}
		for _, line := range []string{"allow x " + got, "allow x " + got + " ANY"} {
			toks, err := ParseRuleWords(line)
			if err != nil || toks[2].Text != c.in || toks[2].Kind != TokenLiteral {
				t.Errorf("%q: %s reads back as %+v (%v)", c.in, line, toks, err)
			}
		}
	}
	for _, in := range []string{substToken, varToken, "a\nb", "a\rb", "\x1b[8m", "\u202e", "\xff"} {
		if got, ok := QuoteLiteral(in); ok {
			t.Errorf("%q: got %s, a rule cannot hold it", in, got)
		}
	}
}

func TestRenderRule(t *testing.T) {
	r := NewRule(VerbDeny, []string{"git", "a b"}, RuleToken{Kind: TokenHAS}, RuleToken{Text: "HAS"})
	r.StdinOnly = true
	if got := r.String(); got != "deny STDIN git 'a b' HAS 'HAS'" {
		t.Errorf("got %q", got)
	}
}
