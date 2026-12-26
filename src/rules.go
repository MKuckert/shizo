package main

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

type config struct {
	trusted       []string
	returnMode    string
	sandboxMode   string
	stdinDefault  string
	projectTrust  string
	unmatchedVerb string
	rules         map[string][]rule
	overrides     map[string]override
	ignored       []ignoredLine
	project       bool
	seen          map[string]bool
	denyAll       bool
	denyReason    string
}

func newConfig() *config {
	return &config{returnMode: "decision", projectTrust: gateOff, rules: map[string][]rule{},
		overrides: map[string]override{}, seen: map[string]bool{}}
}

func denyAllConfig(reason string) *config {
	cfg := newConfig()
	cfg.denyAll, cfg.denyReason = true, reason
	return cfg
}

type ignoredLine struct {
	text   string
	reason string
}

func (c *config) ignore(text, reason string) {
	c.ignored = append(c.ignored, ignoredLine{text, reason})
}

func (c *config) ignoredTexts() []string {
	var out []string
	for _, ig := range c.ignored {
		out = append(out, ig.text)
	}
	return out
}

const (
	gateOff      = "off"
	gateUnderCwd = "under-cwd"
)

type tierScope struct {
	project bool
	global  *config
	baseDir string
}

func projectScope(global *config, rulesPath string) tierScope {
	sc := tierScope{project: true, global: global}
	if abs, err := filepath.Abs(rulesPath); err == nil {
		sc.baseDir = filepath.Dir(abs)
	}
	return sc
}

var euidFn = syscall.Geteuid

func rootBlocksNono(euid int, mode string) error {
	if mode == "nono" && euid == 0 {
		return errors.New("sandbox nono requires a non-root user (euid=0); use 'sandbox dangerously-none' for root environments")
	}
	return nil
}

func loadPolicy(root, projectDir string) *config {
	if !filepath.IsAbs(projectDir) {
		return denyAllConfig(fmt.Sprintf("project directory is missing or not absolute (%q), so the project rules cannot be selected; "+
			"in pi or OpenCode, re-run `shizo install pi-extension` or `shizo install opencode-plugin`: an outdated plugin does not send it", projectDir))
	}
	return loadConfig(filepath.Join(root, "global", "rules"), projectRulesPathFor(projectDir), root)
}

func loadConfig(globalPath, projectPath, root string) *config {
	cfg, err := loadTiers(globalPath, projectPath, root)
	if err != nil {
		return denyAllConfig(err.Error())
	}
	return cfg
}

func loadTiers(globalPath, projectPath, root string) (*config, error) {
	data, err := os.ReadFile(globalPath)
	if err != nil {
		return nil, fmt.Errorf("global rules unreadable (%s): %w", globalPath, err)
	}
	global, err := parseTier(string(data), tierScope{})
	if err != nil {
		return nil, err
	}
	if err := rootBlocksNono(euidFn(), global.sandboxMode); err != nil {
		return nil, err
	}

	var project *config
	if projectPath != "" {
		data, err := readProjectTier(projectPath)
		switch {
		case os.IsNotExist(err):
		case err != nil:
			return nil, fmt.Errorf("project rules unreadable (%s): %w", projectPath, err)
		default:
			if project, err = parseTier(string(data), projectScope(global, projectPath)); err != nil {
				return nil, err
			}
		}
	}

	if global.sandboxMode != "dangerously-none" {
		if err := verifyAttestation(global, project, projectPath, root); err != nil {
			return nil, err
		}
	}
	if project != nil {
		global.merge(project)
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

func checkSize(content string, sc tierScope) error {
	if sc.project && len(content) > maxProjectTier {
		return fmt.Errorf("project rules are larger than %d KiB", maxProjectTier>>10)
	}
	return nil
}

func (c *config) merge(project *config) {
	c.unmatchedVerb = project.unmatchedVerb
	c.trusted = append(c.trusted, project.trusted...)
	c.ignored = append(c.ignored, project.ignored...)
	for verb, rules := range c.rules {
		for i, r := range rules {
			c.rules[verb][i].overriddenBy = project.overrides[overrideID(r)].by
		}
	}
	for verb, rules := range project.rules {
		c.rules[verb] = append(c.rules[verb], rules...)
	}
}

func insideFence(dir, baseDir string) bool {
	return within(dir, baseDir) || baseDir == string(os.PathSeparator)
}

var errNoSandbox = errors.New("global tier must declare a sandbox directive (nono or dangerously-none)")

func parseTier(content string, sc tierScope) (*config, error) {
	if err := checkSize(content, sc); err != nil {
		return nil, err
	}
	cfg := newConfig()
	cfg.project = sc.project
	for _, line := range strings.Split(content, "\n") {
		if skipLine(line) {
			continue
		}
		if err := parseLine(cfg, strings.TrimSpace(line), sc); err != nil {
			return nil, err
		}
	}
	if !sc.project && cfg.sandboxMode == "" {
		return cfg, errNoSandbox
	}
	if sc.project {
		cfg.findOverrides(sc.global)
	}
	return cfg, nil
}

func skipLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

type directive struct {
	values      []string
	expect      string
	field       func(*config) *string
	projectOnly bool
}

var directives = map[string]directive{
	"default": {
		values: []string{verbDeny}, expect: "must be deny", projectOnly: true,
		field: func(c *config) *string { return &c.unmatchedVerb },
	},
	"project-trust": {
		values: []string{gateOff, gateUnderCwd}, expect: "must be off or under-cwd",
		field: func(c *config) *string { return &c.projectTrust },
	},
	"returntype": {
		values: []string{"decision", "automode"}, expect: "must be decision or automode",
		field: func(c *config) *string { return &c.returnMode },
	},
	"sandbox": {
		values: []string{"nono", "dangerously-none"}, expect: "must be nono or dangerously-none",
		field: func(c *config) *string { return &c.sandboxMode },
	},
	"stdin": {
		values: []string{verbAllow, verbAsk, verbDeny}, expect: "must be allow, ask, or deny",
		field: func(c *config) *string { return &c.stdinDefault },
	},
}

func parseLine(cfg *config, line string, sc tierScope) error {
	toks, err := parseRuleWords(line)
	switch {
	case err != nil:
		return fmt.Errorf("malformed rule line: %s (%w)", line, err)
	case len(toks) == 0:
		return nil
	case toks[0].kind != tokLiteral:
		return errors.New("malformed rule line: " + line)
	case startsRule(toks):
		r, err := buildRule(toks[0].text, toks[1:], line)
		if err == nil {
			cfg.rules[r.action] = append(cfg.rules[r.action], r)
		}
		return err
	}

	name := toks[0].text
	d, known := directives[name]
	arg := ""
	if len(toks) == 2 && toks[1].kind == tokLiteral {
		arg = toks[1].text
	}
	switch {
	case !known && name != "trust":
		return errors.New("unknown directive: " + line)
	case d.projectOnly && !sc.project:
		return fmt.Errorf("%s belongs in the project's .shizo, not in the global tier: %s", name, line)
	case sc.project && known && !d.projectOnly:
		cfg.ignore(line, "directive ignored in project tier (global-tier only)")
	case sc.project && name == "trust":
		if dir, err := projectTrustDir(arg, sc); err != nil {
			cfg.ignore(line, "project trust is ignored: "+err.Error())
		} else {
			cfg.trusted = append(cfg.trusted, dir)
		}
	case len(cfg.rules) > 0:
		return errors.New("directive after rules: " + line)
	case cfg.seen[name]:
		return fmt.Errorf("duplicate %s: %s", name, line)
	case !known && !filepath.IsAbs(arg):
		return errors.New("trust needs one absolute directory: " + line)
	case !known:
		cfg.trusted = append(cfg.trusted, arg)
	case !slices.Contains(d.values, arg):
		return fmt.Errorf("%s %s: %s", name, d.expect, line)
	default:
		*d.field(cfg), cfg.seen[name] = arg, true
	}
	return nil
}

func projectTrustDir(arg string, sc tierScope) (string, error) {
	if arg == "" {
		return "", errors.New("malformed line (expected `trust <dir>`; a dir with spaces must be quoted)")
	}
	if sc.global.projectTrust != gateUnderCwd {
		return "", errors.New("the global project-trust gate is off")
	}
	dir := arg
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(sc.baseDir, dir)
	}
	dir = filepath.Clean(dir)
	if !insideFence(dir, sc.baseDir) {
		return "", errors.New("the directory must be inside the project directory (under-cwd fence)")
	}
	return dir, nil
}

func buildRule(action string, toks []ruleToken, raw string) (rule, error) {
	r := rule{action: action, raw: raw}
	bad := func(msg string) (rule, error) { return rule{}, errors.New(msg + ": " + raw) }

	toks, err := r.cutReason(toks)
	if err != nil {
		return rule{}, err
	}
	if len(toks) == 0 {
		return bad("rule needs at least one token")
	}
	if toks[0].kind == tokSTDIN {
		r.stdinOnly = true
		if toks = toks[1:]; len(toks) == 0 {
			return bad("STDIN needs a command after it")
		}
	}

	count := map[tokKind]int{}
	for _, t := range toks {
		count[t.kind]++
	}
	has := slices.IndexFunc(toks, func(t ruleToken) bool { return t.kind == tokHAS })
	switch cmd := toks[0].text; {
	case count[tokSTDIN] > 0:
		return bad("STDIN must be the first token")
	case strings.ContainsRune(cmd, '/') && !filepath.IsAbs(cmd):
		return bad("rule command path must be absolute or a bare name")
	case count[tokANY] > 0 && count[tokHAS] > 0:
		return bad("ANY and HAS may not appear in the same rule")
	case count[tokANY] > 1:
		return bad("at most one ANY per rule")
	case count[tokHAS] > 1:
		return bad("at most one HAS per rule")
	case has == 0:
		return bad("HAS needs a command before it")
	case has > 0 && has != len(toks)-2:
		return bad("HAS must be followed by exactly one token")
	}
	r.tokens = toks
	return r, nil
}

func (r *rule) cutReason(toks []ruleToken) ([]ruleToken, error) {
	r.text = r.raw
	idx := slices.IndexFunc(toks, func(t ruleToken) bool { return t.kind == tokREASON })
	msg := ""
	switch {
	case idx < 0:
		return toks, nil
	case r.action == verbAllow:
		msg = "only deny and ask rules take a reason (single-quote a literal 'reason'): " + r.raw
	case idx == len(toks)-1 || !toks[idx+1].quoted:
		msg = "reason needs one quoted text after it (single-quote a literal 'reason'): " + r.raw
	case idx != len(toks)-2:
		msg = "reason \"<text>\" must be the last part of a rule: " + r.raw
	case strings.TrimSpace(toks[idx+1].text) == "":
		msg = "reason must not be empty: " + r.raw
	case !printable(toks[idx+1].text):
		msg = "reason must not contain control or invisible characters: " + strconv.Quote(r.raw)
	}
	if msg != "" {
		return nil, errors.New(msg)
	}
	r.text, r.reason = strings.TrimSpace(r.raw[:toks[idx].pos]), toks[idx+1].text
	return toks[:idx], nil
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) < 0
}

func parseRuleWords(line string) ([]ruleToken, error) {
	var toks []ruleToken
	for w, err := range syntax.NewParser().WordsSeq(strings.NewReader(line)) {
		if err != nil {
			return nil, err
		}
		tok := ruleToken{pos: int(w.Pos().Offset()), end: int(w.End().Offset())}
		kind := keyword(w)
		if kind == tokREASON && !startsRule(toks) {
			kind = tokLiteral
		}
		if kind == tokLiteral {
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
			tok.text = text
		}
		tok.kind = kind
		toks = append(toks, tok)
	}
	return toks, nil
}

func startsRule(toks []ruleToken) bool {
	return len(toks) > 0 && toks[0].kind == tokLiteral && slices.Contains(verbsByPrecedence, toks[0].text)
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

func keyword(w *syntax.Word) tokKind {
	switch kind := tokKind(w.Lit()); kind {
	case tokANY, tokHAS, tokSTDIN, tokREASON:
		if len(w.Parts) == 1 {
			return kind
		}
	}
	return tokLiteral
}
