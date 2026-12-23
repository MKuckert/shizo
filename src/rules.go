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
	returnMode   string // "decision" (default) or "automode"
	sandboxMode  string // "nono" or "dangerously-none" — required in the global tier, no default
	stdinDefault string // verbAllow (default), verbAsk, or verbDeny
	projectTrust trustGate
	allowRules   []rule
	denyRules    []rule
	askRules     []rule
	ignored      []ignoredLine // project-tier directives without effect (logged)
	denyAll      bool
	denyReason   string
}

// newConfig returns the directive defaults every tier parse starts from.
func newConfig() *config {
	return &config{returnMode: "decision", projectTrust: gateOff}
}

func denyAllConfig(reason string) *config {
	cfg := newConfig()
	cfg.denyAll, cfg.denyReason = true, reason
	return cfg
}

const globalOnlyReason = "directive ignored in project tier (global-tier only)"

// ignoredLine is a project-tier directive the loader dropped, and why.
type ignoredLine struct {
	text   string
	reason string
}

// ignoredTexts lists the ignored lines for the decision log.
func (c *config) ignoredTexts() []string {
	var out []string
	for _, ig := range c.ignored {
		out = append(out, ig.text)
	}
	return out
}

// trustGate is the global project-trust mode (docs/RULES.md: project-trust).
type trustGate string

const (
	gateOff      trustGate = "off"
	gateUnderCwd trustGate = "under-cwd"
)

// tierScope says which tier a file is parsed as. The zero value is the global
// tier; gate and baseDir decide which of a project tier's trust lines count.
type tierScope struct {
	project bool
	gate    trustGate
	baseDir string // the fence base: the project file's absolute directory
}

// projectScope is the one place the fence base is derived, so the loader, the
// attestation check, and the operator commands agree on it. A path that cannot
// be made absolute leaves no base, and nothing is honored.
func projectScope(gate trustGate, rulesPath string) tierScope {
	sc := tierScope{project: true, gate: gate}
	if abs, err := filepath.Abs(rulesPath); err == nil {
		sc.baseDir = filepath.Dir(abs)
	}
	return sc
}

// euidFn is the effective-UID source, overridable in tests.
var euidFn = syscall.Geteuid

// rootBlocksNono returns a deny reason when euid == 0 under sandbox nono.
func rootBlocksNono(euid int, mode string) string {
	if mode == "nono" && euid == 0 {
		return "sandbox nono requires a non-root user (euid=0); use 'sandbox dangerously-none' for root environments"
	}
	return ""
}

// loadPolicy loads the global tier under root and the tier of the session's
// project directory. Without an absolute one it is unknown which project rules
// apply, denies included, so everything denies; there is no fallback to cwd.
func loadPolicy(root, projectDir string) *config {
	if !filepath.IsAbs(projectDir) {
		return denyAllConfig(fmt.Sprintf("project directory is missing or not absolute (%q), so the project rules cannot be selected; "+
			"in pi or OpenCode, re-run `shizo install pi-extension` or `shizo install opencode-plugin`: an outdated plugin does not send it", projectDir))
	}
	return loadConfig(filepath.Join(root, "global", "rules"), projectRulesPathFor(projectDir), root)
}

// loadConfig reads the global tier (required) and project tier (optional).
// Any load/parse failure yields a deny-all config with a reason (§2 step 2).
// A tier that fails attestation (unattested, changed since attest, or a live
// PATH that no longer matches the attested trust-dir snapshot) also yields
// deny-all — see attest_record.go and plans/drafts/PLAN-rule-attestation.md.
func loadConfig(globalPath, projectPath, root string) *config {
	cfg := newConfig()

	globalData, err := os.ReadFile(globalPath)
	if err != nil {
		return denyAllConfig("global rules unreadable (" + globalPath + "): " + err.Error())
	}
	if reason, ok := parseTier(cfg, string(globalData), tierScope{}); !ok {
		return denyAllConfig(reason)
	}
	// sandbox is required in the global tier — absence fails closed (§3).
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
			// The hook only ever loads <project dir>/.shizo, so the file's
			// directory is the one the fence applies to (docs/RULES.md: project-trust).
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

	// dangerously-none: attestation adds latency for zero security value —
	// without a sandbox the agent can rewrite both rules and records.
	if cfg.sandboxMode != "dangerously-none" {
		if reason := verifyAttestation(cfg, globalData, projectPath, projectData, projectPresent, root); reason != "" {
			return denyAllConfig(reason)
		}
	}

	return cfg
}

// projectTrustDir resolves a project-tier trust argument against baseDir. A
// non-empty reason says why the line is ignored (docs/RULES.md: project-trust).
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

// insideFence reports whether dir is baseDir or below it. A /.shizo fences
// against the root, where within()'s "//" prefix matches nothing. Special-cased
// here, not in within(): write containment must keep denying under a root cwd
// or TMPDIR.
func insideFence(dir, baseDir string) bool {
	return within(dir, baseDir) || baseDir == string(os.PathSeparator)
}

// tierState carries the per-file "seen" flags across parseLine calls: rules must
// follow directives, and returntype/sandbox/stdin/project-trust may appear at most once.
type tierState struct {
	sawRule         bool
	sawReturntype   bool
	sawSandbox      bool
	sawStdin        bool
	sawProjectTrust bool
}

// parseTier folds one rules file into cfg. Returns (reason, false) on the first
// malformed line (fail-closed §2 step 2). A project scope restricts loosening directives.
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

// parseLine folds one non-blank, non-comment rule line into cfg, updating st.
// Returns (reason, false) on a malformed or misplaced line. Pure over cfg/st —
// both the fail-closed loader (parseTier) and the validator (validateTier) drive
// it, so its verdict is identical in both.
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

// buildRule validates the token stream of an allow/deny/ask line (§4.1).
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

	// The first literal is the command token — bare name or absolute path.
	// A relative path like ./deploy.sh can never match a resolved absolute path.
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
		// prefix... HAS flag : >=1 prefix token, exactly one literal flag after.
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

// cutReason splits the trailing `reason "<text>"` clause off a rule's tokens
// (docs/RULES.md "Reasons"). text is raw without the clause. A non-empty msg
// is the load error of a malformed clause.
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
	// Harnesses and `shizo test` show the text as is: a control or bidi
	// character could hide or rewrite the rest of the message.
	if !printable(reason) {
		return nil, "", "", "reason must not contain control or invisible characters: " + strconv.Quote(raw)
	}
	return toks[:idx], strings.TrimSpace(raw[:toks[idx].pos]), reason, ""
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) < 0
}

// parseRuleWords splits one rule line into tokens using the shell parser,
// so config quoting matches command quoting. A bare literal ANY/HAS is the
// keyword; a quoted 'ANY'/'HAS' is an ordinary literal argument. `reason` is a
// keyword only in a rule, so `trust reason` still names a directory.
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

// startsRule reports whether the tokens read so far open an allow/ask/deny line.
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

// gluedReason reports whether w starts with a bare `reason` directly followed by
// a quoted part: a clause without its space. As the literal argument it would
// otherwise be, it leaves a deny that never matches.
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

// quotedWord reports whether w is exactly one '…' or "…" string.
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

// keyword returns the keyword kind if w is a bare (unquoted) ANY, HAS, STDIN, or
// reason literal.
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
