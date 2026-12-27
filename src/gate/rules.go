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
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

type Config struct {
	Trusted       []string
	ReturnMode    string
	SandboxMode   string
	StdinDefault  string
	projectTrust  string
	unmatchedVerb string
	Rules         map[string][]Rule
	Overrides     map[string]Override
	Ignored       []IgnoredLine
	project       bool
	seen          map[string]bool
	denyAll       bool
	denyReason    string
}

func NewConfig() *Config {
	return &Config{ReturnMode: "decision", projectTrust: gateOff, Rules: map[string][]Rule{},
		Overrides: map[string]Override{}, seen: map[string]bool{}}
}

func denyAllConfig(reason string) *Config {
	cfg := NewConfig()
	cfg.denyAll, cfg.denyReason = true, reason
	return cfg
}

type IgnoredLine struct {
	Text   string
	Reason string
}

func (c *Config) ignore(text, reason string) {
	c.Ignored = append(c.Ignored, IgnoredLine{text, reason})
}

func (c *Config) IgnoredTexts() []string {
	var out []string
	for _, ig := range c.Ignored {
		out = append(out, ig.Text)
	}
	return out
}

const (
	gateOff      = "off"
	gateUnderCwd = "under-cwd"
)

type TierScope struct {
	Project bool
	Global  *Config
	BaseDir string
}

func ProjectScope(global *Config, rulesPath string) TierScope {
	sc := TierScope{Project: true, Global: global}
	if abs, err := filepath.Abs(rulesPath); err == nil {
		sc.BaseDir = filepath.Dir(abs)
	}
	return sc
}

var Euid = syscall.Geteuid

func RootBlocksNono(euid int, mode string) error {
	if mode == "nono" && euid == 0 {
		return errors.New("sandbox nono requires a non-root user (euid=0); use 'sandbox dangerously-none' for root environments")
	}
	return nil
}

func LoadPolicy(root, projectDir string) *Config {
	if !filepath.IsAbs(projectDir) {
		return denyAllConfig(fmt.Sprintf("project directory is missing or not absolute (%q), so the project rules cannot be selected; "+
			"in pi or OpenCode, re-run `shizo install pi-extension` or `shizo install opencode-plugin`: an outdated plugin does not send it", projectDir))
	}
	return loadConfig(filepath.Join(root, "global", "rules"), ProjectRulesPathFor(projectDir), root)
}

func loadConfig(globalPath, projectPath, root string) *Config {
	cfg, err := loadTiers(globalPath, projectPath, root)
	if err != nil {
		return denyAllConfig(err.Error())
	}
	return cfg
}

func loadTiers(globalPath, projectPath, root string) (*Config, error) {
	data, err := os.ReadFile(globalPath)
	if err != nil {
		return nil, fmt.Errorf("global rules unreadable (%s): %w", globalPath, err)
	}
	global, err := ParseTier(string(data), TierScope{})
	if err != nil {
		return nil, err
	}
	if err := RootBlocksNono(Euid(), global.SandboxMode); err != nil {
		return nil, err
	}

	var project *Config
	if projectPath != "" {
		data, err := readProjectTier(projectPath)
		switch {
		case os.IsNotExist(err):
		case err != nil:
			return nil, fmt.Errorf("project rules unreadable (%s): %w", projectPath, err)
		default:
			if project, err = ParseTier(string(data), ProjectScope(global, projectPath)); err != nil {
				return nil, err
			}
		}
	}

	if global.SandboxMode != "dangerously-none" {
		if err := verifyAttestation(global, project, projectPath, root); err != nil {
			return nil, err
		}
	}
	if project != nil {
		global.Merge(project)
	}
	return global, nil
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

func CheckSize(content string, sc TierScope) error {
	if sc.Project && len(content) > maxProjectTier {
		return fmt.Errorf("project rules are larger than %d KiB", maxProjectTier>>10)
	}
	return nil
}

func (c *Config) Merge(project *Config) {
	c.unmatchedVerb = project.unmatchedVerb
	c.Trusted = append(c.Trusted, project.Trusted...)
	c.Ignored = append(c.Ignored, project.Ignored...)
	for verb, rules := range c.Rules {
		for i, r := range rules {
			c.Rules[verb][i].OverriddenBy = project.Overrides[OverrideID(r)].By
		}
	}
	for verb, rules := range project.Rules {
		c.Rules[verb] = append(c.Rules[verb], rules...)
	}
}

func InsideFence(dir, baseDir string) bool {
	return Within(dir, baseDir) || baseDir == string(os.PathSeparator)
}

var ErrNoSandbox = errors.New("global tier must declare a sandbox directive (nono or dangerously-none)")

func ParseTier(content string, sc TierScope) (*Config, error) {
	if err := CheckSize(content, sc); err != nil {
		return nil, err
	}
	cfg := NewConfig()
	cfg.project = sc.Project
	for _, line := range strings.Split(content, "\n") {
		if SkipLine(line) {
			continue
		}
		if err := ParseLine(cfg, strings.TrimSpace(line), sc); err != nil {
			return nil, err
		}
	}
	if !sc.Project && cfg.SandboxMode == "" {
		return cfg, ErrNoSandbox
	}
	if sc.Project {
		cfg.FindOverrides(sc.Global)
	}
	return cfg, nil
}

func SkipLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

type directive struct {
	values      []string
	expect      string
	field       func(*Config) *string
	projectOnly bool
}

var directives = map[string]directive{
	"default": {
		values: []string{VerbDeny}, expect: "must be deny", projectOnly: true,
		field: func(c *Config) *string { return &c.unmatchedVerb },
	},
	"project-trust": {
		values: []string{gateOff, gateUnderCwd}, expect: "must be off or under-cwd",
		field: func(c *Config) *string { return &c.projectTrust },
	},
	"returntype": {
		values: []string{"decision", "automode"}, expect: "must be decision or automode",
		field: func(c *Config) *string { return &c.ReturnMode },
	},
	"sandbox": {
		values: []string{"nono", "dangerously-none"}, expect: "must be nono or dangerously-none",
		field: func(c *Config) *string { return &c.SandboxMode },
	},
	"stdin": {
		values: []string{VerbAllow, VerbAsk, VerbDeny}, expect: "must be allow, ask, or deny",
		field: func(c *Config) *string { return &c.StdinDefault },
	},
}

func ParseLine(cfg *Config, line string, sc TierScope) error {
	toks, err := ParseRuleWords(line)
	switch {
	case err != nil:
		return fmt.Errorf("malformed rule line: %s (%w)", line, err)
	case len(toks) == 0:
		return nil
	case toks[0].Kind != TokLiteral:
		return errors.New("malformed rule line: " + line)
	case StartsRule(toks):
		r, err := BuildRule(toks[0].Text, toks[1:], line)
		if err == nil {
			cfg.Rules[r.Action] = append(cfg.Rules[r.Action], r)
		}
		return err
	}

	name := toks[0].Text
	d, known := directives[name]
	arg := ""
	if len(toks) == 2 && toks[1].Kind == TokLiteral {
		arg = toks[1].Text
	}
	switch {
	case !known && name != "trust":
		return errors.New("unknown directive: " + line)
	case d.projectOnly && !sc.Project:
		return fmt.Errorf("%s belongs in the project's .shizo, not in the global tier: %s", name, line)
	case sc.Project && known && !d.projectOnly:
		cfg.ignore(line, "directive ignored in project tier (global-tier only)")
	case sc.Project && name == "trust":
		if dir, err := projectTrustDir(arg, sc); err != nil {
			cfg.ignore(line, "project trust is ignored: "+err.Error())
		} else {
			cfg.Trusted = append(cfg.Trusted, dir)
		}
	case len(cfg.Rules) > 0:
		return errors.New("directive after rules: " + line)
	case cfg.seen[name]:
		return fmt.Errorf("duplicate %s: %s", name, line)
	case !known && !filepath.IsAbs(arg):
		return errors.New("trust needs one absolute directory: " + line)
	case !known:
		cfg.Trusted = append(cfg.Trusted, arg)
	case !slices.Contains(d.values, arg):
		return fmt.Errorf("%s %s: %s", name, d.expect, line)
	default:
		*d.field(cfg), cfg.seen[name] = arg, true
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

func BuildRule(action string, toks []RuleToken, raw string) (Rule, error) {
	r := Rule{Action: action, Raw: raw}
	bad := func(msg string) (Rule, error) { return Rule{}, errors.New(msg + ": " + raw) }

	toks, err := r.cutReason(toks)
	if err != nil {
		return Rule{}, err
	}
	if len(toks) == 0 {
		return bad("rule needs at least one token")
	}
	if toks[0].Kind == tokSTDIN {
		r.StdinOnly = true
		if toks = toks[1:]; len(toks) == 0 {
			return bad("STDIN needs a command after it")
		}
	}

	count := map[TokKind]int{}
	for _, t := range toks {
		count[t.Kind]++
	}
	has := slices.IndexFunc(toks, func(t RuleToken) bool { return t.Kind == TokHAS })
	switch cmd := toks[0].Text; {
	case count[tokSTDIN] > 0:
		return bad("STDIN must be the first token")
	case strings.ContainsRune(cmd, '/') && !filepath.IsAbs(cmd):
		return bad("rule command path must be absolute or a bare name")
	case count[TokANY] > 0 && count[TokHAS] > 0:
		return bad("ANY and HAS may not appear in the same rule")
	case count[TokANY] > 1:
		return bad("at most one ANY per rule")
	case count[TokHAS] > 1:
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
	idx := slices.IndexFunc(toks, func(t RuleToken) bool { return t.Kind == tokREASON })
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

func ParseRuleWords(line string) ([]RuleToken, error) {
	var toks []RuleToken
	for w, err := range syntax.NewParser().WordsSeq(strings.NewReader(line)) {
		if err != nil {
			return nil, err
		}
		tok := RuleToken{Pos: int(w.Pos().Offset()), End: int(w.End().Offset())}
		kind := keyword(w)
		if kind == tokREASON && !StartsRule(toks) {
			kind = TokLiteral
		}
		if kind == TokLiteral {
			if StartsRule(toks) && gluedReason(w) {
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

func StartsRule(toks []RuleToken) bool {
	return len(toks) > 0 && toks[0].Kind == TokLiteral && slices.Contains(VerbsByPrecedence, toks[0].Text)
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
	return ok && lit.Value == string(tokREASON) && quoted
}

func keyword(w *syntax.Word) TokKind {
	switch kind := TokKind(w.Lit()); kind {
	case TokANY, TokHAS, tokSTDIN, tokREASON:
		if len(w.Parts) == 1 {
			return kind
		}
	}
	return TokLiteral
}
