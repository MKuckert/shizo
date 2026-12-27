package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"shizo/src/gate"
)

const validateUsage = `usage: shizo validate [--project] [FILE...]

With no FILE, validates the resolved global tier and the project tier in the
current directory. FILE arguments are validated as a global tier unless
--project is given. A project tier is checked against the installed global tier:
its project-trust gate, the rules the project overrides (reported as notes, not
warnings), and the rules that block a project rule. Exit 0 when no errors (warnings allowed), 1 on errors,
2 on a usage problem.`

type level string

const (
	levelError level = "error"
	levelWarn  level = "warning"
	levelNote  level = "note"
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
		targets = append(targets, target{gate.GlobalRulesPath(), false, false})
		if cwd, err := os.Getwd(); err == nil {
			targets = append(targets, target{gate.ProjectRulesPathFor(cwd), true, true})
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
			findings = append(findings, validateProject(t.file, string(data))...)
		default:
			findings = append(findings, validateFile(t.file, string(data), gate.TierScope{})...)
		}
	}
	return report(c.stdout, findings)
}

func validateProject(file, content string) []finding {
	sc := gate.ProjectScope(gate.InstalledGlobal(), file)
	if err := gate.CheckSize(content, sc); err != nil {
		return []finding{{file, 0, levelError, err.Error()}}
	}
	return validateFile(file, content, sc)
}

func validateFile(file, content string, sc gate.TierScope) []finding {
	tier := gate.NewTier()
	var out []finding
	add := func(line int, lvl level, msg string) { out = append(out, finding{file, line, lvl, msg}) }

	ruleLine := map[string]int{}
	trustLine := map[string]int{}
	firstLine := map[string]int{}
	for i, line := range strings.Split(content, "\n") {
		if gate.SkipLine(line) {
			continue
		}
		line, trusted := strings.TrimSpace(line), len(tier.Trusted)
		if err := gate.ParseLine(tier, line, sc); err != nil {
			add(i+1, levelError, err.Error())
			continue
		}
		ruleLine[line] = i + 1
		if len(tier.Trusted) > trusted {
			trustLine[tier.Trusted[trusted]] = i + 1
		}
		verb, _, _ := strings.Cut(line, " ")
		if first, repeated := firstLine[line]; !repeated {
			firstLine[line] = i + 1
		} else if slices.Contains(gate.VerbsByPrecedence, verb) {
			add(i+1, levelWarn, fmt.Sprintf("duplicate rule (first seen on line %d): %s", first, line))
		}
	}

	if !sc.Project && tier.SandboxMode == "" {
		add(0, levelError, gate.ErrNoSandbox.Error())
	}
	for _, r := range slices.Concat(tier.Rules[gate.VerbDeny], tier.Rules[gate.VerbAsk], tier.Rules[gate.VerbAllow]) {
		for _, msg := range lintRule(r, tier) {
			add(ruleLine[r.Raw], levelWarn, msg)
		}
	}
	if sc.Project {
		tier.FindOverrides(sc.Global)
		lintOverrides(tier, sc.Global, func(r gate.Rule, lvl level, msg string) { add(ruleLine[r.Raw], lvl, msg) })
	}
	for _, ig := range tier.Ignored {
		add(ruleLine[ig.Text], levelWarn, ig.Reason+": "+ig.Text)
	}
	for _, dir := range tier.Trusted {
		for _, msg := range lintTrustDir(dir, sc) {
			add(trustLine[dir], levelWarn, msg)
		}
	}
	slices.SortStableFunc(out, func(a, b finding) int { return a.line - b.line })
	return out
}

func lintRule(r gate.Rule, tier *gate.Tier) []string {
	var out []string
	if r.Tokens[0].Kind == gate.TokLiteral {
		switch base := filepath.Base(r.Tokens[0].Text); {
		case gate.UncondDeny[base]:
			out = append(out, fmt.Sprintf("rule has no effect: %q is unconditionally denied: %s", base, r.Raw))
		case gate.SafeBuiltins[base]:
			out = append(out, fmt.Sprintf("rule has no effect: %q is a safe builtin (always allowed before rules): %s", base, r.Raw))
		}
	}
	if r.Action != gate.VerbDeny {
		denies := tier.Rules[gate.VerbDeny]
		if i := slices.IndexFunc(denies, func(d gate.Rule) bool { return denyShadows(r, d) }); i >= 0 {
			out = append(out, fmt.Sprintf("%s rule is fully shadowed by deny rule %q (deny always wins): %s", r.Action, denies[i].Raw, r.Raw))
		}
	}
	if r.Action == gate.VerbAllow && r.StdinOnly && tier.StdinDefault == gate.VerbDeny {
		out = append(out, "STDIN allow rule has no effect under 'stdin deny': "+r.Raw)
	}
	return out
}

func denyShadows(a, d gate.Rule) bool {
	prefix, rest := d.Split()
	words, _ := a.Split()
	exact := len(rest) == 0
	if d.StdinOnly && !a.StdinOnly || !exact && (rest[0].Kind != gate.TokANY || len(rest) > 1) ||
		len(words) < len(prefix) || exact && len(a.Tokens) != len(prefix) {
		return false
	}
	for i, t := range prefix {
		if !gate.MatchTok(i, t.Text, words[i].Text, words[0].Text) {
			return false
		}
	}
	return true
}

func lintOverrides(tier, global *gate.Tier, add func(r gate.Rule, lvl level, msg string)) {
	for _, o := range tier.SortedOverrides() {
		add(o.By[0], levelNote, gate.OverrideNote(o.Global))
	}
	for _, r := range slices.Concat(tier.Rules[gate.VerbAsk], tier.Rules[gate.VerbAllow]) {
		if g := blockingRule(tier, global, r); g != nil {
			add(r, levelWarn, fmt.Sprintf("%s rule has no effect: it doesn't override the stricter global rule %q: %s", r.Action, g.Text, r.Raw))
		}
	}
}

func blockingRule(tier, global *gate.Tier, r gate.Rule) *gate.Rule {
	for _, g := range slices.Concat(global.Rules[gate.VerbDeny], global.Rules[gate.VerbAsk]) {
		lifted := slices.ContainsFunc(tier.Overrides[gate.OverrideID(g)].By, func(e gate.Rule) bool { return overlaps(e, r) })
		blocks := gate.Covers(g, r) || denyShadows(r, g) || g.Key() == r.Key()
		if blocks && !lifted && gate.Strictness[g.Action] > gate.Strictness[r.Action] {
			return &g
		}
	}
	return nil
}

func lintTrustDir(dir string, sc gate.TierScope) []string {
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
	base, baseErr := filepath.EvalSymlinks(sc.BaseDir)
	real, err := filepath.EvalSymlinks(dir)
	if sc.Project && baseErr == nil && err == nil && !gate.InsideFence(real, base) {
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
		switch f.level {
		case levelError:
			paint = col.error
		case levelNote:
			paint = col.success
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
