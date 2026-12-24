package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const validateUsage = `usage: shizo validate [--project] [FILE...]

With no FILE, validates the resolved global tier and the project tier in the
current directory. FILE arguments are validated as a global tier unless
--project is given. A project tier is checked against the project-trust gate of
the installed global tier. Exit 0 when no errors (warnings allowed), 1 on errors,
2 on a usage problem.`

type level int

const (
	levelError level = iota
	levelWarn
)

func (l level) String() string {
	if l == levelError {
		return "error"
	}
	return "warning"
}

type finding struct {
	file  string
	line  int
	level level
	msg   string
}

func runValidate(args []string, stdout, stderr io.Writer) int {
	project := false
	var paths []string
	for _, a := range args {
		switch {
		case a == "--project":
			project = true
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, validateUsage)
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "validate: unknown flag %q\n\n%s\n", a, validateUsage)
			return 2
		default:
			paths = append(paths, a)
		}
	}

	type target struct {
		file     string
		project  bool
		optional bool
	}
	var targets []target
	if len(paths) == 0 {
		targets = append(targets, target{globalRulesPath(), false, false})
		if cwd, err := os.Getwd(); err == nil {
			targets = append(targets, target{projectRulesPathFor(cwd), true, true})
		}
	} else {
		for _, p := range paths {
			targets = append(targets, target{p, project, false})
		}
	}

	gate := gateOff
	for _, t := range targets {
		if t.project {
			gate = projectTrustGateFor(globalRulesPath())
			break
		}
	}

	var findings []finding
	for _, t := range targets {
		data, err := os.ReadFile(t.file)
		if err != nil {
			if t.optional && os.IsNotExist(err) {
				fmt.Fprintf(stdout, "%s: not present, skipped\n", t.file)
				continue
			}
			findings = append(findings, finding{t.file, 0, levelError, "unreadable: " + err.Error()})
			continue
		}
		var sc tierScope
		if t.project {
			sc = projectScope(gate, t.file)
		}
		findings = append(findings, validateFile(t.file, string(data), sc)...)
	}

	return report(stdout, findings)
}

func validateFile(file, content string, sc tierScope) []finding {
	cfg := newConfig()
	var st tierState
	var out []finding

	lineByRaw := map[string]int{}
	trustLine := map[string]int{}
	seenRule := map[string]int{}

	for i, line := range strings.Split(content, "\n") {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		beforeTrust := len(cfg.trusted)
		reason, ok := parseLine(cfg, trimmed, sc, &st)
		if !ok {
			out = append(out, finding{file, lineNo, levelError, reason})
			continue
		}
		lineByRaw[trimmed] = lineNo
		if len(cfg.trusted) > beforeTrust {
			trustLine[cfg.trusted[beforeTrust]] = lineNo
		}
		if strings.HasPrefix(trimmed, "allow ") || strings.HasPrefix(trimmed, "deny ") || strings.HasPrefix(trimmed, "ask ") {
			if first, dup := seenRule[trimmed]; dup {
				out = append(out, finding{file, lineNo, levelWarn,
					fmt.Sprintf("duplicate rule (first seen on line %d): %s", first, trimmed)})
			} else {
				seenRule[trimmed] = lineNo
			}
		}
	}

	if !sc.project && !st.sawSandbox {
		out = append(out, finding{file, 0, levelError,
			"global tier must declare a sandbox directive (nono or dangerously-none)"})
	}
	out = append(out, lintDeadRules(cfg, file, lineByRaw)...)
	out = append(out, lintShadowedRules(cfg, file, lineByRaw)...)
	out = append(out, lintIgnoredDirectives(cfg, file, lineByRaw)...)
	out = append(out, lintTrustDirs(cfg, file, trustLine)...)
	if sc.project {
		out = append(out, lintTrustSymlinks(cfg, file, sc.baseDir, trustLine)...)
	}
	out = append(out, lintDeadStdinRules(cfg, file, lineByRaw)...)

	sort.SliceStable(out, func(i, j int) bool { return out[i].line < out[j].line })
	return out
}

func lintDeadRules(cfg *config, file string, lineOf map[string]int) []finding {
	var out []finding
	check := func(r rule) {
		cmd, ok := ruleCommand(r)
		if !ok {
			return
		}
		base := filepath.Base(cmd)
		switch {
		case uncondDeny[base]:
			out = append(out, finding{file, lineOf[r.raw], levelWarn,
				fmt.Sprintf("rule has no effect: %q is unconditionally denied: %s", base, r.raw)})
		case safeBuiltins[base]:
			out = append(out, finding{file, lineOf[r.raw], levelWarn,
				fmt.Sprintf("rule has no effect: %q is a safe builtin (always allowed before rules): %s", base, r.raw)})
		}
	}
	for _, r := range cfg.allowRules {
		check(r)
	}
	for _, r := range cfg.denyRules {
		check(r)
	}
	for _, r := range cfg.askRules {
		check(r)
	}
	return out
}

func lintShadowedRules(cfg *config, file string, lineOf map[string]int) []finding {
	var out []finding
	check := func(action string, rules []rule) {
		for _, a := range rules {
			for _, d := range cfg.denyRules {
				if denyShadows(a, d) {
					out = append(out, finding{file, lineOf[a.raw], levelWarn,
						fmt.Sprintf("%s rule is fully shadowed by deny rule %q (deny always wins): %s", action, d.raw, a.raw)})
					break
				}
			}
		}
	}
	check(verbAllow, cfg.allowRules)
	check(verbAsk, cfg.askRules)
	return out
}

func lintIgnoredDirectives(cfg *config, file string, lineOf map[string]int) []finding {
	var out []finding
	for _, ig := range cfg.ignored {
		out = append(out, finding{file, lineOf[ig.text], levelWarn, ig.reason + ": " + ig.text})
	}
	return out
}

// The fence is lexical, so the hook accepts such a symlink
// (docs/ARCHITECTURE.md "Residual risks").
func lintTrustSymlinks(cfg *config, file, baseDir string, lineOf map[string]int) []finding {
	base, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return nil
	}
	var out []finding
	for _, dir := range cfg.trusted {
		if real, err := filepath.EvalSymlinks(dir); err == nil && !insideFence(real, base) {
			out = append(out, finding{file, lineOf[dir], levelWarn,
				"trusted directory leads out of the project through a symlink: " + dir + " -> " + real})
		}
	}
	return out
}

func lintTrustDirs(cfg *config, file string, lineOf map[string]int) []finding {
	var out []finding
	for _, dir := range cfg.trusted {
		if msg, ok := checkTrustDir(dir); !ok {
			out = append(out, finding{file, lineOf[dir], levelWarn, msg})
		}
	}
	return out
}

func checkTrustDir(dir string) (string, bool) {
	fi, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "trusted directory does not exist: " + dir, false
		}
		return "trusted directory not readable: " + dir + " (" + err.Error() + ")", false
	}
	if !fi.IsDir() {
		return "trusted path is not a directory: " + dir, false
	}
	return "", true
}

func lintDeadStdinRules(cfg *config, file string, lineOf map[string]int) []finding {
	if cfg.stdinDefault != verbDeny {
		return nil
	}
	var out []finding
	check := func(r rule) {
		if r.stdinOnly && r.action == verbAllow {
			out = append(out, finding{file, lineOf[r.raw], levelWarn,
				"STDIN allow rule has no effect under 'stdin deny': " + r.raw})
		}
	}
	for _, r := range cfg.allowRules {
		check(r)
	}
	return out
}

func ruleCommand(r rule) (string, bool) {
	if len(r.tokens) == 0 || r.tokens[0].kind != tokLiteral {
		return "", false
	}
	return r.tokens[0].text, true
}

func denyShadows(a, d rule) bool {
	if d.stdinOnly && !a.stdinOnly {
		return false
	}
	var prefix []string
	trailingAny := false
	for i, t := range d.tokens {
		switch t.kind {
		case tokLiteral:
			if trailingAny {
				return false
			}
			prefix = append(prefix, t.text)
		case tokANY:
			if i != len(d.tokens)-1 {
				return false
			}
			trailingAny = true
		case tokHAS:
			return false
		}
	}

	if len(a.tokens) < len(prefix) {
		return false
	}
	for i := range prefix {
		if a.tokens[i].kind != tokLiteral {
			return false
		}
		if i == 0 {
			aCmd, dCmd := a.tokens[0].text, prefix[0]
			dHasSlash := strings.ContainsRune(dCmd, '/')
			aHasSlash := strings.ContainsRune(aCmd, '/')
			switch {
			case !dHasSlash && !aHasSlash:
				if aCmd != dCmd {
					return false
				}
			case !dHasSlash && aHasSlash:
				if dCmd != filepath.Base(aCmd) {
					return false
				}
			case dHasSlash && !aHasSlash:
				return false
			default:
				if aCmd != dCmd {
					return false
				}
			}
		} else if a.tokens[i].text != prefix[i] {
			return false
		}
	}
	if trailingAny {
		return true
	}
	return len(a.tokens) == len(prefix)
}

func report(w io.Writer, findings []finding) int {
	col := newColorer(w)
	errors, warnings := 0, 0
	for _, f := range findings {
		f.file, f.msg = escapeHidden(f.file), escapeHidden(f.msg)
		var lvl string
		switch f.level {
		case levelError:
			errors++
			lvl = col.error(f.level.String())
		default:
			warnings++
			lvl = col.warning(f.level.String())
		}
		if f.line > 0 {
			fmt.Fprintf(w, "%s:%d: %s: %s\n", f.file, f.line, lvl, f.msg)
		} else {
			fmt.Fprintf(w, "%s: %s: %s\n", f.file, lvl, f.msg)
		}
	}
	summary := fmt.Sprintf("%d error(s), %d warning(s)", errors, warnings)
	if errors > 0 {
		fmt.Fprintln(w, col.error(summary))
		return 1
	}
	fmt.Fprintln(w, col.success(summary))
	return 0
}
