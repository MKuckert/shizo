package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"shizo/src/gate"
)

const addUsage = `shizo add — build one project rule from a command.

usage: shizo add [--allow|--ask|--deny] [--any|--has|--exact] "<command>"

Asks with a short menu which segment of the command the rule is for, what it
does, and how much it matches, then shows the command's result before and after.
Up/Down or j/k moves, Enter selects, Esc or Ctrl-C cancels. The rule is merged
into the project tier <cwd>/.shizo as with 'shizo edit --merge': nothing is
written or attested until you answer the final question with y.

  --allow, --ask, --deny  skip the question what the rule does
  --any                   match a prefix of the command, then anything
  --has                   match a flag anywhere after a prefix; not with --allow
  --exact                 match only this command

Quote the command, or the shell takes its quotes, pipes and redirections away.
Options that would change nothing are left out. If none is left, or no rule can
change the command's result, this says why and exits 1.

Run this in a terminal and outside the sandbox. Never touches the hook pipeline.`

func runAdd(c *cli, args []string) int {
	action, mode := "", ""
	pick := func(group *string, flag, value string) flagFunc {
		return func([]string) (int, error) {
			if *group != "" {
				return 0, errors.New(flag + ": only one flag of its kind")
			}
			*group = value
			return 0, nil
		}
	}
	words, rc, done := c.parse(args, argSpec{max: len(args), flags: map[string]flagFunc{
		"--allow": pick(&action, "--allow", gate.VerbAllow),
		"--ask":   pick(&action, "--ask", gate.VerbAsk),
		"--deny":  pick(&action, "--deny", gate.VerbDeny),
		"--any":   pick(&mode, "--any", modeANY),
		"--has":   pick(&mode, "--has", modeHAS),
		"--exact": pick(&mode, "--exact", modeExact),
	}})
	switch {
	case done:
		return rc
	case action == gate.VerbAllow && mode == modeHAS:
		return c.misuse("--allow --has would allow any other argument too")
	case len(words) != 1:
		return c.misuse("needs exactly one command, in quotes")
	case strings.TrimSpace(words[0]) == "":
		return c.misuse("no command given")
	case gate.InSandbox():
		return c.fail(errInSandbox)
	}

	in, ok := confirmTerminal(c.stdout)
	if !ok {
		c.fail(errors.New("needs a terminal for its questions; run it in one, without redirecting stdin or stdout"))
		return 2
	}
	tier, err := gate.OperatorTier(false)
	if err != nil {
		return c.fail(printableError(err))
	}
	w := addWizard{cli: c, command: words[0], cwd: filepath.Dir(tier.Abs), tier: tier, in: in}
	draft, err := w.run(action, mode)
	switch {
	case errors.Is(err, errRefused):
		return 1
	case errors.Is(err, errCancelled):
		fmt.Fprintln(c.stdout, "cancelled — nothing written")
		return 0
	case err != nil:
		return c.fail(printableError(err))
	}
	return c.mergeIntoTier(tier, draft)
}

var (
	errCancelled = errors.New("cancelled")
	errRefused   = errors.New("refused")
)

type addWizard struct {
	*cli
	command, cwd string
	tier         gate.TierFile
	in           io.Reader
}

func (w addWizard) run(action, mode string) (line string, err error) {
	data, err := os.ReadFile(gate.GlobalRulesPath())
	if err != nil {
		return "", fmt.Errorf("global tier: %w", err)
	}
	global := string(data)
	project, err := readSnapshot(w.tier.Path)
	if err != nil {
		return "", err
	}
	cfg, onFile, err := parseTiers(global, project.data, w.tier.Path)
	if err != nil {
		return "", err
	}
	if err := globalUsable(cfg.SandboxMode); err != nil {
		fmt.Fprintf(w.stderr, "add: warning: every command stays denied until this is fixed: %s\n", printableError(err))
	}

	seg, err := w.pickSegment(cfg)
	if err != nil {
		return "", err
	}
	o, err := w.pickOption(seg, action, mode, cfg.StdinDefault, onFile)
	if err != nil {
		return "", err
	}
	merged, err := mergeRules(project.data, o.line())
	if err != nil {
		return "", err
	}
	after, _, err := parseTiers(global, merged, w.tier.Path)
	if err != nil {
		return "", err
	}

	notes := o.notes
	if cmd := o.rule.Tokens[0].Text; strings.Contains(cmd, "/") && gate.Within(cmd, w.cwd) {
		notes = append(notes, "the command is inside this project, so the rule won't match in a checkout elsewhere")
	}
	fmt.Fprintf(w.stdout, "\nrule: %s\n", escapeHidden(o.line()))
	for _, n := range notes {
		fmt.Fprintf(w.stdout, "note: %s\n", escapeHidden(n))
	}
	fmt.Fprintln(w.stdout, "\nbefore:")
	w.preview(cfg)
	fmt.Fprintln(w.stdout, "\nafter:")
	w.preview(after)
	fmt.Fprintln(w.stdout)
	return o.line(), nil
}

func globalUsable(sandboxMode string) error {
	if sandboxMode != "nono" {
		return nil
	}
	if err := gate.RootBlocksNono(gate.Euid(), sandboxMode); err != nil {
		return err
	}
	cfg, rec, err := gate.ReadGlobalAttestation()
	if err != nil {
		return err
	}
	return gate.CheckRecord(cfg, rec, os.Getenv("PATH"))
}

func (w addWizard) preview(cfg *gate.Config) {
	out, logs := gate.Decide(w.command, w.cwd, cfg, addEnviron())
	out.Reason = escapeHidden(out.Reason)
	for i := range logs {
		logs[i].Resolved, logs[i].Rule = escapeHidden(logs[i].Resolved), escapeHidden(logs[i].Rule)
		for j, a := range logs[i].Argv {
			logs[i].Argv[j] = escapeHidden(a)
		}
	}
	renderTest(w.stdout, out, logs)
}

func addEnviron() gate.Environ {
	env := gate.CurrentEnviron()
	env.Sandboxed = true
	return env
}

func parseTiers(global, project, projectPath string) (*gate.Config, []tierRule, error) {
	cfg, err := gate.ParseTier(global, gate.TierScope{})
	if errors.Is(err, gate.ErrNoSandbox) {
		return nil, nil, err
	}
	if err != nil {
		return nil, nil, fmt.Errorf("global tier: %w", err)
	}
	own, err := gate.ParseTier(project, gate.ProjectScope(cfg, projectPath))
	if err != nil {
		return nil, nil, fmt.Errorf("project tier: %w", err)
	}
	overridable := len(cfg.Overridable()) > 0
	globals := map[string]int{}
	for verb, rules := range cfg.Rules {
		globals[verb] = len(rules)
	}
	cfg.Merge(own)
	var onFile []tierRule
	for _, verb := range gate.VerbsByPrecedence {
		for i, r := range cfg.Rules[verb] {
			tier := cfg
			if i >= globals[verb] {
				tier = own
			}
			onFile = append(onFile, tierRule{r, tier.Tier(), overridable && tier == cfg})
		}
	}
	return cfg, onFile, nil
}

type segment struct {
	argv     []string
	shown    string
	verdict  string
	resolved string
	stdinFed bool
	blocked  string
}

func splitSegments(command, cwd string, cfg *gate.Config, env gate.Environ) ([]segment, error) {
	open := gate.NewConfig()
	open.SandboxMode, open.Trusted = cfg.SandboxMode, cfg.Trusted
	open.Rules[gate.VerbAllow] = []gate.Rule{gate.NewRule(gate.VerbAllow, nil, gate.RuleToken{Kind: gate.TokANY})}
	best, possible := gate.Decide(command, cwd, open, env)
	_, now := gate.Decide(command, cwd, cfg, env)

	hopeless := gate.DenialOutsideSegments(command, cwd, env)
	if best.Kind == gate.KindDeny && !slices.ContainsFunc(possible, func(cl gate.CmdLog) bool { return cl.Decision == gate.VerbDeny }) {
		hopeless = best.Reason
	}
	if hopeless != "" {
		return nil, errors.New("no rule can change this: " + hopeless)
	}

	var segs []segment
	for i, cl := range possible {
		s := segment{argv: cl.Tokens(), shown: cmp.Or(strings.Join(cl.Argv, " "), "<assignment>"),
			verdict: now[i].Decision, resolved: cl.Resolved, stdinFed: cl.StdinFed}
		if cl.Decision == gate.VerbDeny {
			s.blocked = cl.Reason()
		} else if s.resolved == "builtin" {
			s.blocked = "safe builtin, always allowed without a rule"
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return nil, errors.New("there is no command here that needs a rule")
	}
	return segs, nil
}

func (w addWizard) pickSegment(cfg *gate.Config) (segment, error) {
	segs, err := splitSegments(w.command, w.cwd, cfg, addEnviron())
	if err != nil {
		return segment{}, err
	}
	var blocked []string
	items := make([]menuItem, len(segs))
	for i, s := range segs {
		items[i].text = fmt.Sprintf("%-5s %s", s.verdict, s.shown)
		if s.blocked != "" {
			blocked = append(blocked, s.shown+": "+s.blocked)
			items[i] = menuItem{items[i].text + "   (" + s.blocked + ")", true}
		}
	}
	if len(blocked) == len(segs) {
		return segment{}, w.refuse("no rule can change this", blocked)
	}
	if len(segs) == 1 {
		return segs[0], nil
	}
	i, err := w.ask("Add a rule for which command?", items)
	return segs[i], err
}

func (w addWizard) pickOption(s segment, action, mode, stdinDefault string, onFile []tierRule) (option, error) {
	opts, err := w.usableOptions(s, action, mode, onFile)
	narrow := func(title string, of, label func(option) string) {
		if err == nil {
			opts, err = w.narrow(title, opts, of, label)
		}
	}
	if action == "" {
		narrow("What should the rule do?", func(o option) string { return o.rule.Action }, verbLabel)
	}
	still := map[string]string{gate.VerbAsk: "asked", gate.VerbDeny: "denied"}[stdinDefault]
	if err == nil && opts[0].rule.Action == gate.VerbAllow && s.stdinFed && still != "" {
		fmt.Fprintf(w.stdout, "note: this command reads stdin, so it is still %s because of the global `stdin %s`\n", still, stdinDefault)
	}
	if mode == "" {
		narrow("Match how?", func(o option) string { return o.mode }, modeLabel)
	}
	if err == nil && opts[0].mode == modeHAS {
		narrow("Which flag?", func(o option) string { return o.flag }, func(o option) string { return flagLabel(o.flag, s.argv) })
	}
	if err == nil && opts[0].mode != modeExact {
		narrow("Match which prefix?", option.line, option.label)
	}
	if err != nil {
		return option{}, err
	}
	return opts[0], nil
}

const maxAddArgs = 100

func (w addWizard) usableOptions(s segment, action, mode string, onFile []tierRule) ([]option, error) {
	if len(s.argv)-1 > maxAddArgs {
		return nil, fmt.Errorf("the command has more than %d arguments; write its rule with 'shizo edit'", maxAddArgs)
	}
	cmd := s.argv[0]
	if strings.Contains(cmd, "/") {
		cmd = s.resolved
	}
	if _, ok := gate.QuoteLiteral(cmd); !ok {
		return nil, errors.New("a rule cannot hold this command's path: " + cmd)
	}
	var opts []option
	var blockers []string
	for _, verb := range []string{gate.VerbAllow, gate.VerbAsk, gate.VerbDeny} {
		for _, o := range ruleOptions(verb, cmd, s.argv) {
			if action != "" && action != verb || mode != "" && mode != o.mode {
				continue
			}
			if o = assess(o, onFile); o.covered == nil {
				opts = append(opts, o)
			} else if b := o.covered.tier + ": " + gate.RenderRule(o.covered.Rule); !slices.Contains(blockers, b) {
				blockers = append(blockers, b)
			}
		}
	}
	switch {
	case len(opts) > 0:
		return opts, nil
	case len(blockers) > 0:
		return nil, w.refuse("no such rule would change anything, because of", blockers)
	case mode == modeHAS:
		return nil, errors.New("the command has no flag for --has")
	}
	return nil, errors.New("a rule cannot hold one of the words (a substitution, or a line break or hidden character); only --any or --has can match it")
}

func (w addWizard) narrow(title string, opts []option, of, label func(option) string) ([]option, error) {
	var values []string
	var items []menuItem
	for _, o := range opts {
		if v := of(o); !slices.Contains(values, v) {
			values = append(values, v)
			items = append(items, menuItem{text: label(o)})
		}
	}
	i, err := w.ask(title, items)
	return slices.DeleteFunc(opts, func(o option) bool { return of(o) != values[i] }), err
}

func verbLabel(o option) string {
	what := map[string]string{gate.VerbAllow: "run it without asking", gate.VerbAsk: "always ask first", gate.VerbDeny: "never run it"}
	return fmt.Sprintf("%-5s  %s", o.rule.Action, what[o.rule.Action])
}

func modeLabel(o option) string {
	switch o.mode {
	case modeANY:
		return "ANY    a prefix, then anything"
	case modeHAS:
		return "HAS    a flag, wherever it stands after a prefix"
	}
	return "exact  " + o.label()
}

func flagLabel(flag string, argv []string) string {
	if slices.ContainsFunc(argv[1:], func(a string) bool { return strings.HasPrefix(a, flag+"=") }) {
		return flag + "   (any value)"
	}
	return flag
}

func (o option) label() string {
	s := gate.RenderTokens(o.rule)
	if len(o.notes) > 0 {
		s += "   (" + strings.Join(o.notes, "; ") + ")"
	}
	return s
}

func (w addWizard) refuse(what string, because []string) error {
	fmt.Fprintf(w.stderr, "add: %s:\n", what)
	for _, b := range because {
		fmt.Fprintf(w.stderr, "  %s\n", escapeHidden(b))
	}
	return errRefused
}

func (w addWizard) ask(title string, items []menuItem) (int, error) {
	i, ok, err := choose(w.in, w.stdout, newMenu(title, items))
	if err == nil && !ok {
		err = errCancelled
	}
	return i, err
}
