package main

import (
	"fmt"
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
	trusted      []string
	returnMode   string
	sandboxMode  string
	stdinDefault string
	projectTrust trustGate
	allowRules   []rule
	denyRules    []rule
	askRules     []rule
	ignored      []ignoredLine
	denyAll      bool
	denyReason   string
}

func newConfig() *config {
	return &config{returnMode: "decision", projectTrust: gateOff}
}

func denyAllConfig(reason string) *config {
	cfg := newConfig()
	cfg.denyAll, cfg.denyReason = true, reason
	return cfg
}

const globalOnlyReason = "directive ignored in project tier (global-tier only)"

type ignoredLine struct {
	text   string
	reason string
}

func (c *config) ignoredTexts() []string {
	var out []string
	for _, ig := range c.ignored {
		out = append(out, ig.text)
	}
	return out
}

type trustGate string

const (
	gateOff      trustGate = "off"
	gateUnderCwd trustGate = "under-cwd"
)

type tierScope struct {
	project bool
	gate    trustGate
	baseDir string
}

func projectScope(gate trustGate, rulesPath string) tierScope {
	sc := tierScope{project: true, gate: gate}
	if abs, err := filepath.Abs(rulesPath); err == nil {
		sc.baseDir = filepath.Dir(abs)
	}
	return sc
}

var euidFn = syscall.Geteuid

func rootBlocksNono(euid int, mode string) string {
	if mode == "nono" && euid == 0 {
		return "sandbox nono requires a non-root user (euid=0); use 'sandbox dangerously-none' for root environments"
	}
	return ""
}

func loadPolicy(root, projectDir string) *config {
	if !filepath.IsAbs(projectDir) {
		return denyAllConfig(fmt.Sprintf("project directory is missing or not absolute (%q), so the project rules cannot be selected; "+
			"in pi or OpenCode, re-run `shizo install pi-extension` or `shizo install opencode-plugin`: an outdated plugin does not send it", projectDir))
	}
	return loadConfig(filepath.Join(root, "global", "rules"), projectRulesPathFor(projectDir), root)
}

func loadConfig(globalPath, projectPath, root string) *config {
	cfg := newConfig()

	globalData, err := os.ReadFile(globalPath)
	if err != nil {
		return denyAllConfig("global rules unreadable (" + globalPath + "): " + err.Error())
	}
	if reason, ok := parseTier(cfg, string(globalData), tierScope{}); !ok {
		return denyAllConfig(reason)
	}
	if cfg.sandboxMode == "" {
		return denyAllConfig("global tier must declare a sandbox directive (nono or dangerously-none)")
	}
	if reason := rootBlocksNono(euidFn(), cfg.sandboxMode); reason != "" {
		return denyAllConfig(reason)
	}

	var projectData []byte
	projectPresent := false
	if projectPath != "" {
		data, err := os.ReadFile(projectPath)
		if err == nil {
			projectPresent = true
			projectData = data
			if reason, ok := parseTier(cfg, string(data), projectScope(cfg.projectTrust, projectPath)); !ok {
				return denyAllConfig(reason)
			}
		} else if !os.IsNotExist(err) {
			return denyAllConfig("project rules unreadable (" + projectPath + "): " + err.Error())
		}
	}

	if cfg.stdinDefault == "" {
		cfg.stdinDefault = verbAllow
	}

	if cfg.sandboxMode != "dangerously-none" {
		if reason := verifyAttestation(cfg, globalData, projectPath, projectData, projectPresent, root); reason != "" {
			return denyAllConfig(reason)
		}
	}

	return cfg
}

func projectTrustDir(toks []ruleToken, sc tierScope) (dir, reason string) {
	if len(toks) != 2 || toks[1].kind != tokLiteral || toks[1].text == "" {
		return "", "malformed line (expected `trust <dir>`; a dir with spaces must be quoted)"
	}
	if sc.gate != gateUnderCwd {
		return "", "the global project-trust gate is off"
	}
	dir = toks[1].text
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(sc.baseDir, dir)
	}
	dir = filepath.Clean(dir)
	if !insideFence(dir, sc.baseDir) {
		return "", "the directory must be inside the project directory (under-cwd fence)"
	}
	return dir, ""
}

func insideFence(dir, baseDir string) bool {
	return within(dir, baseDir) || baseDir == string(os.PathSeparator)
}

type tierState struct {
	sawRule         bool
	sawReturntype   bool
	sawSandbox      bool
	sawStdin        bool
	sawProjectTrust bool
}

func parseTier(cfg *config, content string, sc tierScope) (string, bool) {
	var st tierState
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if reason, ok := parseLine(cfg, trimmed, sc, &st); !ok {
			return reason, false
		}
	}
	return "", true
}

func parseLine(cfg *config, trimmed string, sc tierScope, st *tierState) (string, bool) {
	toks, err := parseRuleWords(trimmed)
	if err != nil {
		return "malformed rule line: " + trimmed + " (" + err.Error() + ")", false
	}
	if len(toks) == 0 {
		return "", true
	}

	head := toks[0]
	if head.kind != tokLiteral {
		return "malformed rule line: " + trimmed, false
	}

	switch head.text {
	case "trust":
		if sc.project {
			dir, reason := projectTrustDir(toks, sc)
			if reason != "" {
				cfg.ignored = append(cfg.ignored, ignoredLine{trimmed, "project trust is ignored: " + reason})
				return "", true
			}
			cfg.trusted = append(cfg.trusted, dir)
			return "", true
		}
		if st.sawRule {
			return "directive after rules: " + trimmed, false
		}
		if len(toks) != 2 || toks[1].kind != tokLiteral || !filepath.IsAbs(toks[1].text) {
			return "trust needs one absolute directory: " + trimmed, false
		}
		cfg.trusted = append(cfg.trusted, toks[1].text)

	case "project-trust":
		if sc.project {
			cfg.ignored = append(cfg.ignored, ignoredLine{trimmed, globalOnlyReason})
			return "", true
		}
		if st.sawRule {
			return "directive after rules: " + trimmed, false
		}
		if st.sawProjectTrust {
			return "duplicate project-trust: " + trimmed, false
		}
		if len(toks) != 2 || toks[1].kind != tokLiteral ||
			(toks[1].text != string(gateOff) && toks[1].text != string(gateUnderCwd)) {
			return "project-trust must be off or under-cwd: " + trimmed, false
		}
		cfg.projectTrust = trustGate(toks[1].text)
		st.sawProjectTrust = true

	case "returntype":
		if sc.project {
			cfg.ignored = append(cfg.ignored, ignoredLine{trimmed, globalOnlyReason})
			return "", true
		}
		if st.sawRule {
			return "directive after rules: " + trimmed, false
		}
		if st.sawReturntype {
			return "duplicate returntype: " + trimmed, false
		}
		if len(toks) != 2 || (toks[1].text != "decision" && toks[1].text != "automode") {
			return "returntype must be decision or automode: " + trimmed, false
		}
		cfg.returnMode = toks[1].text
		st.sawReturntype = true

	case "sandbox":
		if sc.project {
			cfg.ignored = append(cfg.ignored, ignoredLine{trimmed, globalOnlyReason})
			return "", true
		}
		if st.sawRule {
			return "directive after rules: " + trimmed, false
		}
		if st.sawSandbox {
			return "duplicate sandbox: " + trimmed, false
		}
		if len(toks) != 2 || toks[1].kind != tokLiteral ||
			(toks[1].text != "nono" && toks[1].text != "dangerously-none") {
			return "sandbox must be nono or dangerously-none: " + trimmed, false
		}
		cfg.sandboxMode = toks[1].text
		st.sawSandbox = true

	case "stdin":
		if sc.project {
			cfg.ignored = append(cfg.ignored, ignoredLine{trimmed, globalOnlyReason})
			return "", true
		}
		if st.sawRule {
			return "directive after rules: " + trimmed, false
		}
		if st.sawStdin {
			return "duplicate stdin: " + trimmed, false
		}
		if len(toks) != 2 || toks[1].kind != tokLiteral ||
			(toks[1].text != verbAllow && toks[1].text != verbAsk && toks[1].text != verbDeny) {
			return "stdin must be allow, ask, or deny: " + trimmed, false
		}
		cfg.stdinDefault = toks[1].text
		st.sawStdin = true

	case verbAllow:
		r, reason, ok := buildRule(verbAllow, toks[1:], trimmed)
		if !ok {
			return reason, false
		}
		cfg.allowRules = append(cfg.allowRules, r)
		st.sawRule = true

	case verbDeny:
		r, reason, ok := buildRule(verbDeny, toks[1:], trimmed)
		if !ok {
			return reason, false
		}
		cfg.denyRules = append(cfg.denyRules, r)
		st.sawRule = true

	case verbAsk:
		r, reason, ok := buildRule(verbAsk, toks[1:], trimmed)
		if !ok {
			return reason, false
		}
		cfg.askRules = append(cfg.askRules, r)
		st.sawRule = true

	default:
		return "unknown directive: " + trimmed, false
	}

	return "", true
}

func buildRule(action string, toks []ruleToken, raw string) (rule, string, bool) {
	toks, text, reason, msg := cutReason(action, toks, raw)
	if msg != "" {
		return rule{}, msg, false
	}
	if len(toks) == 0 {
		return rule{}, "rule needs at least one token: " + raw, false
	}

	stdinOnly := false
	if toks[0].kind == tokSTDIN {
		stdinOnly = true
		toks = toks[1:]
		if len(toks) == 0 {
			return rule{}, "STDIN needs a command after it: " + raw, false
		}
	}

	anyCount, hasCount, hasIdx := 0, 0, -1
	for i, t := range toks {
		switch t.kind {
		case tokANY:
			anyCount++
		case tokHAS:
			hasCount++
			hasIdx = i
		case tokSTDIN:
			return rule{}, "STDIN must be the first token: " + raw, false
		}
	}

	if toks[0].kind == tokLiteral && strings.ContainsRune(toks[0].text, '/') && !filepath.IsAbs(toks[0].text) {
		return rule{}, "rule command path must be absolute or a bare name: " + raw, false
	}

	if anyCount > 0 && hasCount > 0 {
		return rule{}, "ANY and HAS may not appear in the same rule: " + raw, false
	}
	if anyCount > 1 {
		return rule{}, "at most one ANY per rule: " + raw, false
	}
	if hasCount > 1 {
		return rule{}, "at most one HAS per rule: " + raw, false
	}
	if hasCount == 1 {
		if hasIdx == 0 {
			return rule{}, "HAS needs a command before it: " + raw, false
		}
		if hasIdx != len(toks)-2 {
			return rule{}, "HAS must be followed by exactly one token: " + raw, false
		}
		if toks[hasIdx+1].kind != tokLiteral {
			return rule{}, "HAS token must be a literal: " + raw, false
		}
	}

	return rule{action: action, tokens: toks, raw: raw, text: text, reason: reason, stdinOnly: stdinOnly}, "", true
}

func cutReason(action string, toks []ruleToken, raw string) (rest []ruleToken, text, reason, msg string) {
	idx := slices.IndexFunc(toks, func(t ruleToken) bool { return t.kind == tokREASON })
	switch {
	case idx < 0:
		return toks, raw, "", ""
	case action == verbAllow:
		return nil, "", "", "only deny and ask rules take a reason (single-quote a literal 'reason'): " + raw
	case idx == len(toks)-1 || !toks[idx+1].quoted:
		return nil, "", "", "reason needs one quoted text after it (single-quote a literal 'reason'): " + raw
	case idx != len(toks)-2:
		return nil, "", "", "reason \"<text>\" must be the last part of a rule: " + raw
	}
	reason = toks[idx+1].text
	if strings.TrimSpace(reason) == "" {
		return nil, "", "", "reason must not be empty: " + raw
	}
	if !printable(reason) {
		return nil, "", "", "reason must not contain control or invisible characters: " + strconv.Quote(raw)
	}
	return toks[:idx], strings.TrimSpace(raw[:toks[idx].pos]), reason, ""
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) < 0
}

func parseRuleWords(line string) ([]ruleToken, error) {
	p := syntax.NewParser()
	var toks []ruleToken
	for w, err := range p.WordsSeq(strings.NewReader(line)) {
		if err != nil {
			return nil, err
		}
		pos, end := int(w.Pos().Offset()), int(w.End().Offset())
		if kw, ok := keyword(w); ok && (kw != tokREASON || startsRule(toks)) {
			toks = append(toks, ruleToken{kind: kw, pos: pos, end: end})
			continue
		}
		if startsRule(toks) && gluedReason(w) {
			return nil, fmt.Errorf("reason needs a space before its text (quote the whole word if it is an argument)")
		}
		text, kind := resolveWord(w, true)
		if kind != kindLiteral {
			return nil, fmt.Errorf("non-literal token in rule")
		}
		toks = append(toks, ruleToken{text: text, kind: tokLiteral, quoted: quotedWord(w), pos: pos, end: end})
	}
	return toks, nil
}

func startsRule(toks []ruleToken) bool {
	if len(toks) == 0 || toks[0].kind != tokLiteral {
		return false
	}
	switch toks[0].text {
	case verbAllow, verbAsk, verbDeny:
		return true
	}
	return false
}

func gluedReason(w *syntax.Word) bool {
	if len(w.Parts) < 2 {
		return false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	if !ok || lit.Value != "reason" {
		return false
	}
	switch w.Parts[1].(type) {
	case *syntax.SglQuoted, *syntax.DblQuoted:
		return true
	}
	return false
}

func quotedWord(w *syntax.Word) bool {
	if len(w.Parts) != 1 {
		return false
	}
	switch x := w.Parts[0].(type) {
	case *syntax.SglQuoted:
		return !x.Dollar
	case *syntax.DblQuoted:
		return !x.Dollar
	}
	return false
}

func keyword(w *syntax.Word) (tokKind, bool) {
	if len(w.Parts) != 1 {
		return 0, false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	if !ok {
		return 0, false
	}
	switch lit.Value {
	case "ANY":
		return tokANY, true
	case "HAS":
		return tokHAS, true
	case "STDIN":
		return tokSTDIN, true
	case "reason":
		return tokREASON, true
	}
	return 0, false
}
