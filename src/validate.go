package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const validateUsage = `usage: shizo validate [--project] [FILE...]

With no FILE, validates the resolved global tier and the project tier in the
current directory. FILE arguments are validated as a global tier unless
--project is given. A project tier is checked against the project-trust gate of
the installed global tier. Exit 0 when no errors (warnings allowed), 1 on errors,
2 on a usage problem.`

type level string

const (
	levelError level = "error"
	levelWarn  level = "warning"
)

type finding struct {
	file  string
	line  int
	level level
	msg   string
}

func runValidate(c *cli, args []string) int {
	project := false
	paths, rc, done := c.parse(args, argSpec{max: len(args), flags: map[string]flagFunc{"--project": on(&project)}})
	if done {
		return rc
	}

	type target struct {
		file     string
		project  bool
		optional bool
	}
	var targets []target
	for _, p := range paths {
		targets = append(targets, target{p, project, false})
	}
	if len(paths) == 0 {
		targets = append(targets, target{globalRulesPath(), false, false})
		if cwd, err := os.Getwd(); err == nil {
			targets = append(targets, target{projectRulesPathFor(cwd), true, true})
		}
	}

	var findings []finding
	for _, t := range targets {
		data, err := os.ReadFile(t.file)
		switch {
		case t.optional && os.IsNotExist(err):
			fmt.Fprintf(c.stdout, "%s: not present, skipped\n", t.file)
		case err != nil:
			findings = append(findings, finding{t.file, 0, levelError, "unreadable: " + err.Error()})
		case t.project:
			findings = append(findings, validateFile(t.file, string(data), projectScope(installedGate(), t.file))...)
		default:
			findings = append(findings, validateFile(t.file, string(data), tierScope{})...)
		}
	}
	return report(c.stdout, findings)
}

func validateFile(file, content string, sc tierScope) []finding {
	cfg := newConfig()
	var out []finding
	add := func(line int, lvl level, msg string) { out = append(out, finding{file, line, lvl, msg}) }

	ruleLine := map[string]int{} // by text, the last line that has it
	trustLine := map[string]int{}
	seen := map[string]int{}
	for i, line := range strings.Split(content, "\n") {
		if skipLine(line) {
			continue
		}
		line, trusted := strings.TrimSpace(line), len(cfg.trusted)
		if err := parseLine(cfg, line, sc); err != nil {
			add(i+1, levelError, err.Error())
			continue
		}
		ruleLine[line] = i + 1
		if len(cfg.trusted) > trusted {
			trustLine[cfg.trusted[trusted]] = i + 1
		}
		if verb, _, _ := strings.Cut(line, " "); !slices.Contains(verbsByPrecedence, verb) {
			continue
		}
		if first, dup := seen[line]; dup {
			add(i+1, levelWarn, fmt.Sprintf("duplicate rule (first seen on line %d): %s", first, line))
		} else {
			seen[line] = i + 1
		}
	}

	if !sc.project && cfg.sandboxMode == "" {
		add(0, levelError, errNoSandbox.Error())
	}
	for _, r := range slices.Concat(cfg.rules[verbDeny], cfg.rules[verbAsk], cfg.rules[verbAllow]) {
		for _, msg := range lintRule(r, cfg) {
			add(ruleLine[r.raw], levelWarn, msg)
		}
	}
	for _, ig := range cfg.ignored {
		add(ruleLine[ig.text], levelWarn, ig.reason+": "+ig.text)
	}
	for _, dir := range cfg.trusted {
		for _, msg := range lintTrustDir(dir, sc) {
			add(trustLine[dir], levelWarn, msg)
		}
	}
	slices.SortStableFunc(out, func(a, b finding) int { return a.line - b.line })
	return out
}

// lintRule lists why the rule has no effect.
func lintRule(r rule, cfg *config) []string {
	var out []string
	if r.tokens[0].kind == tokLiteral {
		switch base := filepath.Base(r.tokens[0].text); {
		case uncondDeny[base]:
			out = append(out, fmt.Sprintf("rule has no effect: %q is unconditionally denied: %s", base, r.raw))
		case safeBuiltins[base]:
			out = append(out, fmt.Sprintf("rule has no effect: %q is a safe builtin (always allowed before rules): %s", base, r.raw))
		}
	}
	if r.action != verbDeny {
		denies := cfg.rules[verbDeny]
		if i := slices.IndexFunc(denies, func(d rule) bool { return denyShadows(r, d) }); i >= 0 {
			out = append(out, fmt.Sprintf("%s rule is fully shadowed by deny rule %q (deny always wins): %s", r.action, denies[i].raw, r.raw))
		}
	}
	if r.action == verbAllow && r.stdinOnly && cfg.stdinDefault == verbDeny {
		out = append(out, "STDIN allow rule has no effect under 'stdin deny': "+r.raw)
	}
	return out
}

func denyShadows(a, d rule) bool {
	prefix, rest := d.split()
	words, _ := a.split()
	exact := len(rest) == 0
	if d.stdinOnly && !a.stdinOnly || !exact && (rest[0].kind != tokANY || len(rest) > 1) ||
		len(words) < len(prefix) || exact && len(a.tokens) != len(prefix) {
		return false
	}
	for i, t := range prefix {
		if !matchTok(i, t.text, words[i].text, words[0].text) {
			return false
		}
	}
	return true
}

func lintTrustDir(dir string, sc tierScope) []string {
	fi, err := os.Stat(dir)
	switch {
	case os.IsNotExist(err):
		return []string{"trusted directory does not exist: " + dir}
	case err != nil:
		return []string{"trusted directory not readable: " + dir + " (" + err.Error() + ")"}
	}
	var out []string
	if !fi.IsDir() {
		out = append(out, "trusted path is not a directory: "+dir)
	}
	// The fence is lexical, so the hook accepts such a symlink
	// (docs/ARCHITECTURE.md "Residual risks").
	base, baseErr := filepath.EvalSymlinks(sc.baseDir)
	real, err := filepath.EvalSymlinks(dir)
	if sc.project && baseErr == nil && err == nil && !insideFence(real, base) {
		out = append(out, "trusted directory leads out of the project through a symlink: "+dir+" -> "+real)
	}
	return out
}

func report(w io.Writer, findings []finding) int {
	col := newColorer(w)
	count := map[level]int{}
	for _, f := range findings {
		count[f.level]++
		paint, at := col.warning, ""
		if f.level == levelError {
			paint = col.error
		}
		if f.line > 0 {
			at = fmt.Sprintf(":%d", f.line)
		}
		fmt.Fprintf(w, "%s%s: %s: %s\n", escapeHidden(f.file), at, paint(string(f.level)), escapeHidden(f.msg))
	}
	summary := fmt.Sprintf("%d error(s), %d warning(s)", count[levelError], count[levelWarn])
	if count[levelError] > 0 {
		fmt.Fprintln(w, col.error(summary))
		return 1
	}
	fmt.Fprintln(w, col.success(summary))
	return 0
}
