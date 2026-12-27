package gate

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

type Tier struct {
	Trusted       []string
	ReturnMode    string
	SandboxMode   string
	StdinDefault  string
	projectTrust  string
	unmatchedVerb string
	Rules         Rules
	overrides     map[string]Override
	Ignored       []IgnoredLine
	project       bool
	seen          map[string]bool
}

func newTier() *Tier {
	return &Tier{ReturnMode: "decision", projectTrust: gateOff, Rules: Rules{},
		overrides: map[string]Override{}, seen: map[string]bool{}}
}

type Policy struct {
	Trusted       []string
	ReturnMode    string
	SandboxMode   string
	StdinDefault  string
	Rules         Rules
	Ignored       []string
	unmatchedVerb string
	denyAll       bool
	denyReason    string
}

func denyAllPolicy(reason string) *Policy {
	return &Policy{ReturnMode: "decision", denyAll: true, denyReason: reason}
}

type IgnoredLine struct {
	Text   string
	Reason string
}

func (t *Tier) ignore(text, reason string) {
	t.Ignored = append(t.Ignored, IgnoredLine{text, reason})
}

const (
	gateOff      = "off"
	gateUnderCwd = "under-cwd"
)

type TierScope struct {
	Project bool
	Global  *Tier
	BaseDir string
}

func ProjectScope(global *Tier, rulesPath string) TierScope {
	sc := TierScope{Project: true, Global: global}
	if abs, err := filepath.Abs(rulesPath); err == nil {
		sc.BaseDir = filepath.Dir(abs)
	}
	return sc
}

var euid = syscall.Geteuid

func rootBlocksNono(global *Tier) error {
	if global.SandboxMode == "nono" && euid() == 0 {
		return errors.New("sandbox nono requires a non-root user (euid=0); use 'sandbox dangerously-none' for root environments")
	}
	return nil
}

var loadLimit = 15 * time.Second

func LoadPolicy(root, projectDir string) *Policy {
	if !filepath.IsAbs(projectDir) {
		return denyAllPolicy(fmt.Sprintf("project directory is missing or not absolute (%q), so the project rules cannot be selected; "+
			"in pi or OpenCode, re-run `shizo install pi-extension` or `shizo install opencode-plugin`: an outdated plugin does not send it", projectDir))
	}
	loaded := make(chan *Policy, 1)
	go func() {
		loaded <- loadPolicy(filepath.Join(root, "global", "rules"), ProjectRulesPathFor(projectDir), root)
	}()
	select {
	case p := <-loaded:
		return p
	case <-time.After(loadLimit):
		return denyAllPolicy(fmt.Sprintf("loading the rules took longer than %s; check the size and type of the rule files", loadLimit))
	}
}

func loadPolicy(globalPath, projectPath, root string) *Policy {
	p, err := loadTiers(globalPath, projectPath, root)
	if err != nil {
		return denyAllPolicy(err.Error())
	}
	return p
}

func loadTiers(globalPath, projectPath, root string) (*Policy, error) {
	data, err := os.ReadFile(globalPath)
	if err != nil {
		return nil, fmt.Errorf("global rules unreadable (%s): %w", globalPath, err)
	}
	global, err := ParseTier(string(data), TierScope{})
	if err != nil {
		return nil, err
	}
	if err := rootBlocksNono(global); err != nil {
		return nil, err
	}

	var project *Tier
	if projectPath != "" {
		data, err := readProjectTier(projectPath)
		switch {
		case os.IsNotExist(err):
		case err != nil:
			return nil, fmt.Errorf("project rules unreadable (%s): %w", projectPath, err)
		default:
			if project, err = parseTierWithoutOverrides(string(data), ProjectScope(global, projectPath)); err != nil {
				return nil, err
			}
		}
	}

	if global.SandboxMode != "dangerously-none" {
		if err := verifyAttestation(global, project, projectPath, root); err != nil {
			return nil, err
		}
	}
	return Merge(global, project), nil
}

const maxProjectTier = 256 << 10

func readProjectTier(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxProjectTier+1))
}

func Merge(global, project *Tier) *Policy {
	p := &Policy{Trusted: slices.Clone(global.Trusted), ReturnMode: global.ReturnMode,
		SandboxMode: global.SandboxMode, StdinDefault: global.StdinDefault, Rules: Rules{}}
	if project == nil {
		project = &Tier{}
	}
	p.unmatchedVerb = project.unmatchedVerb
	p.Trusted = append(p.Trusted, project.Trusted...)
	for _, ig := range slices.Concat(global.Ignored, project.Ignored) {
		p.Ignored = append(p.Ignored, ig.Text)
	}
	for _, verb := range verbsByPrecedence {
		for _, r := range global.Rules[verb] {
			r.OverriddenBy = project.OverridersOf(r)
			p.Rules[verb] = append(p.Rules[verb], r)
		}
		p.Rules[verb] = append(p.Rules[verb], project.Rules[verb]...)
	}
	return p
}

func InsideFence(dir, baseDir string) bool {
	return within(dir, baseDir) || baseDir == string(os.PathSeparator)
}

var ErrNoSandbox = errors.New("global tier must declare a sandbox directive (nono or dangerously-none)")

type TierLine struct {
	No    int
	Text  string
	Trust string
	Err   error
}

func ParseTier(content string, sc TierScope) (*Tier, error) {
	tier, err := parseTierWithoutOverrides(content, sc)
	if err == nil {
		tier.findOverrides(sc.Global)
	}
	return tier, err
}

func parseTierWithoutOverrides(content string, sc TierScope) (*Tier, error) {
	tier, lines, err := parseLines(content, sc, true)
	if n := len(lines); n > 0 && lines[n-1].Err != nil {
		return nil, lines[n-1].Err
	}
	return tier, err
}

func ParseLines(content string, sc TierScope) (*Tier, []TierLine, error) {
	tier, lines, err := parseLines(content, sc, false)
	if err == nil {
		tier.findOverrides(sc.Global)
	}
	return tier, lines, err
}

func parseLines(content string, sc TierScope, stopAtError bool) (*Tier, []TierLine, error) {
	if sc.Project && len(content) > maxProjectTier {
		return nil, nil, fmt.Errorf("project rules are larger than %d KiB", maxProjectTier>>10)
	}
	tier := newTier()
	tier.project = sc.Project
	var lines []TierLine
	for i, text := range strings.Split(content, "\n") {
		if SkipLine(text) {
			continue
		}
		l := TierLine{No: i + 1, Text: strings.TrimSpace(text)}
		trusted := len(tier.Trusted)
		l.Err = parseLine(tier, l.Text, sc)
		if len(tier.Trusted) > trusted {
			l.Trust = tier.Trusted[trusted]
		}
		lines = append(lines, l)
		if stopAtError && l.Err != nil {
			return tier, lines, nil
		}
	}
	if !sc.Project && tier.SandboxMode == "" {
		return tier, lines, ErrNoSandbox
	}
	return tier, lines, nil
}

func SkipLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

type directive struct {
	values      []string
	expect      string
	field       func(*Tier) *string
	projectOnly bool
}

var directives = map[string]directive{
	"default": {
		values: []string{VerbDeny}, expect: "must be deny", projectOnly: true,
		field: func(t *Tier) *string { return &t.unmatchedVerb },
	},
	"project-trust": {
		values: []string{gateOff, gateUnderCwd}, expect: "must be off or under-cwd",
		field: func(t *Tier) *string { return &t.projectTrust },
	},
	"returntype": {
		values: []string{"decision", "automode"}, expect: "must be decision or automode",
		field: func(t *Tier) *string { return &t.ReturnMode },
	},
	"sandbox": {
		values: []string{"nono", "dangerously-none"}, expect: "must be nono or dangerously-none",
		field: func(t *Tier) *string { return &t.SandboxMode },
	},
	"stdin": {
		values: []string{VerbAllow, VerbAsk, VerbDeny}, expect: "must be allow, ask, or deny",
		field: func(t *Tier) *string { return &t.StdinDefault },
	},
}

func parseLine(t *Tier, line string, sc TierScope) error {
	toks, err := parseRuleWords(line)
	switch {
	case err != nil:
		return malformed(line, err)
	case len(toks) == 0:
		return nil
	case toks[0].Kind != TokenLiteral:
		return errors.New("malformed rule line: " + line)
	case startsRule(toks):
		r, err := buildRule(toks[0].Text, toks[1:], line)
		if err == nil {
			r.Project = sc.Project
			t.Rules[r.Action] = append(t.Rules[r.Action], r)
		}
		return err
	}

	name := toks[0].Text
	d, known := directives[name]
	arg := ""
	if len(toks) == 2 && toks[1].Kind == TokenLiteral {
		arg = toks[1].Text
	}
	switch {
	case !known && name != "trust":
		return errors.New("unknown directive: " + line)
	case d.projectOnly && !sc.Project:
		return fmt.Errorf("%s belongs in the project's .shizo, not in the global tier: %s", name, line)
	case sc.Project && known && !d.projectOnly:
		t.ignore(line, "directive ignored in project tier (global-tier only)")
	case sc.Project && name == "trust":
		if dir, err := projectTrustDir(arg, sc); err != nil {
			t.ignore(line, "project trust is ignored: "+err.Error())
		} else {
			t.Trusted = append(t.Trusted, dir)
		}
	case len(t.Rules) > 0:
		return errors.New("directive after rules: " + line)
	case t.seen[name]:
		return fmt.Errorf("duplicate %s: %s", name, line)
	case !known && !filepath.IsAbs(arg):
		return errors.New("trust needs one absolute directory: " + line)
	case !known:
		t.Trusted = append(t.Trusted, arg)
	case !slices.Contains(d.values, arg):
		return fmt.Errorf("%s %s: %s", name, d.expect, line)
	default:
		*d.field(t), t.seen[name] = arg, true
	}
	return nil
}

func projectTrustDir(arg string, sc TierScope) (string, error) {
	if arg == "" {
		return "", errors.New("malformed line (expected `trust <dir>`; a dir with spaces must be quoted)")
	}
	if sc.Global.projectTrust != gateUnderCwd {
		return "", errors.New("the global project-trust gate is off")
	}
	dir := arg
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(sc.BaseDir, dir)
	}
	dir = filepath.Clean(dir)
	if !InsideFence(dir, sc.BaseDir) {
		return "", errors.New("the directory must be inside the project directory (under-cwd fence)")
	}
	return dir, nil
}

func ParseRule(line string) (Rule, []RuleToken, error) {
	toks, err := parseRuleWords(line)
	if err != nil {
		return Rule{}, nil, malformed(line, err)
	}
	if !startsRule(toks) {
		return Rule{}, nil, errors.New("not an allow, ask, or deny rule: " + line)
	}
	r, err := buildRule(toks[0].Text, toks[1:], line)
	return r, toks, err
}

func malformed(line string, err error) error {
	return fmt.Errorf("malformed rule line: %s (%w)", line, err)
}

func buildRule(action string, toks []RuleToken, raw string) (Rule, error) {
	r := Rule{Action: action, Raw: raw}
	bad := func(msg string) (Rule, error) { return Rule{}, errors.New(msg + ": " + raw) }

	toks, err := r.cutReason(toks)
	if err != nil {
		return Rule{}, err
	}
	if len(toks) == 0 {
		return bad("rule needs at least one token")
	}
	if toks[0].Kind == tokenSTDIN {
		r.StdinOnly = true
		if toks = toks[1:]; len(toks) == 0 {
			return bad("STDIN needs a command after it")
		}
	}

	count := map[TokenKind]int{}
	for _, t := range toks {
		count[t.Kind]++
	}
	has := slices.IndexFunc(toks, func(t RuleToken) bool { return t.Kind == TokenHAS })
	switch cmd := toks[0].Text; {
	case count[tokenSTDIN] > 0:
		return bad("STDIN must be the first token")
	case strings.ContainsRune(cmd, '/') && !filepath.IsAbs(cmd):
		return bad("rule command path must be absolute or a bare name")
	case count[TokenANY] > 0 && count[TokenHAS] > 0:
		return bad("ANY and HAS may not appear in the same rule")
	case count[TokenANY] > 1:
		return bad("at most one ANY per rule")
	case count[TokenHAS] > 1:
		return bad("at most one HAS per rule")
	case has == 0:
		return bad("HAS needs a command before it")
	case has > 0 && has != len(toks)-2:
		return bad("HAS must be followed by exactly one token")
	}
	r.Tokens = toks
	return r, nil
}

func (r *Rule) cutReason(toks []RuleToken) ([]RuleToken, error) {
	r.Text = r.Raw
	idx := slices.IndexFunc(toks, func(t RuleToken) bool { return t.Kind == tokenREASON })
	msg := ""
	switch {
	case idx < 0:
		return toks, nil
	case r.Action == VerbAllow:
		msg = "only deny and ask rules take a reason (single-quote a literal 'reason'): " + r.Raw
	case idx == len(toks)-1 || !toks[idx+1].quoted:
		msg = "reason needs one quoted text after it (single-quote a literal 'reason'): " + r.Raw
	case idx != len(toks)-2:
		msg = "reason \"<text>\" must be the last part of a rule: " + r.Raw
	case strings.TrimSpace(toks[idx+1].Text) == "":
		msg = "reason must not be empty: " + r.Raw
	case !Printable(toks[idx+1].Text):
		msg = "reason must not contain control or invisible characters: " + strconv.Quote(r.Raw)
	}
	if msg != "" {
		return nil, errors.New(msg)
	}
	r.Text, r.Reason = strings.TrimSpace(r.Raw[:toks[idx].Pos]), toks[idx+1].Text
	return toks[:idx], nil
}

func Printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) < 0
}

func parseRuleWords(line string) ([]RuleToken, error) {
	var toks []RuleToken
	for w, err := range syntax.NewParser().WordsSeq(strings.NewReader(line)) {
		if err != nil {
			return nil, err
		}
		tok := RuleToken{Pos: int(w.Pos().Offset()), End: int(w.End().Offset())}
		kind := keyword(w)
		if kind == tokenREASON && !startsRule(toks) {
			kind = TokenLiteral
		}
		if kind == TokenLiteral {
			if startsRule(toks) && gluedReason(w) {
				return nil, errors.New("reason needs a space before its text (quote the whole word if it is an argument)")
			}
			text, resolved := resolveWord(w, true)
			if resolved != kindLiteral {
				return nil, errors.New("non-literal token in rule")
			}
			if len(w.Parts) == 1 {
				quoted, dollar := isQuoted(w.Parts[0])
				tok.quoted = quoted && !dollar
			}
			tok.Text = text
		}
		tok.Kind = kind
		toks = append(toks, tok)
	}
	return toks, nil
}

func startsRule(toks []RuleToken) bool {
	return len(toks) > 0 && toks[0].Kind == TokenLiteral && slices.Contains(verbsByPrecedence, toks[0].Text)
}

func isQuoted(p syntax.WordPart) (quoted, dollar bool) {
	switch x := p.(type) {
	case *syntax.SglQuoted:
		return true, x.Dollar
	case *syntax.DblQuoted:
		return true, x.Dollar
	}
	return false, false
}

func gluedReason(w *syntax.Word) bool {
	if len(w.Parts) < 2 {
		return false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	quoted, _ := isQuoted(w.Parts[1])
	return ok && lit.Value == string(tokenREASON) && quoted
}

func keyword(w *syntax.Word) TokenKind {
	switch kind := TokenKind(w.Lit()); kind {
	case TokenANY, TokenHAS, tokenSTDIN, tokenREASON:
		if len(w.Parts) == 1 {
			return kind
		}
	}
	return TokenLiteral
}
