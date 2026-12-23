package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The `add` subcommand is operator-only, like edit/validate/test: it never
// touches the hook pipeline. It builds one rule from a command and hands it to
// the merge step of `edit --merge`, which asks, writes, and attests. See
// docs/RULES.md "Adding one rule".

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

func runAdd(args []string, stdout, stderr io.Writer) int {
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "add: "+format+"\n\n%s\n", append(a, addUsage)...)
		return 2
	}
	var action, mode string
	var commands []string
	for _, a := range args {
		group, value := &action, strings.TrimPrefix(a, "--")
		switch a {
		case "-h", "--help":
			fmt.Fprintln(stdout, addUsage)
			return 0
		case "--allow", "--ask", "--deny":
		case "--any", "--has":
			group, value = &mode, strings.ToUpper(value)
		case "--exact":
			group = &mode
		default:
			if strings.HasPrefix(a, "-") {
				return usage("unknown flag %q", a)
			}
			commands = append(commands, a)
			continue
		}
		if *group != "" {
			return usage("%s: only one flag of its kind", a)
		}
		*group = value
	}
	switch {
	case action == verbAllow && mode == modeHAS:
		return usage("--allow --has would allow any other argument too")
	case len(commands) != 1:
		return usage("needs exactly one command, in quotes")
	case strings.TrimSpace(commands[0]) == "":
		return usage("no command given")
	}

	fail := func(err error) int {
		fmt.Fprintf(stderr, "add: %s\n", escapeHidden(err.Error()))
		return 1
	}
	if isSandbox() {
		return fail(errors.New("this command must be run outside the sandbox"))
	}
	in, ok := confirmTerminal(stdout)
	if !ok {
		fmt.Fprintln(stderr, "add: needs a terminal for its questions; run it in one, without redirecting stdin or stdout")
		return 2
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err)
	}
	w := addWizard{command: commands[0], cwd: cwd, tier: projectRulesPathFor(cwd), in: in, stdout: stdout, stderr: stderr}
	draft, err := w.run(action, mode)
	switch {
	case errors.Is(err, errRefused):
		return 1
	case errors.Is(err, errCancelled):
		fmt.Fprintln(stdout, "cancelled — nothing written")
		return 0
	case err != nil:
		return fail(err)
	}
	return mergeIntoTier(w.tier, false, draft, stdout, stderr)
}

var (
	errCancelled = errors.New("cancelled")
	errRefused   = errors.New("refused") // and the reason is printed
)

type addWizard struct {
	command, cwd   string
	tier           string // the project tier's path
	in             io.Reader
	stdout, stderr io.Writer
}

// run asks for the rule and previews it. It writes nothing.
func (w addWizard) run(action, mode string) (line string, err error) {
	global, err := os.ReadFile(globalRulesPath())
	if err != nil {
		return "", fmt.Errorf("global tier: %w", err)
	}
	project, err := readTierFile(w.tier)
	if err != nil {
		return "", err
	}
	cfg, onFile, err := parseTiers(string(global), string(project.data), w.tier)
	if err != nil {
		return "", err
	}
	if cfg.sandboxMode == "nono" {
		reason := rootBlocksNono(euidFn(), cfg.sandboxMode)
		if reason == "" {
			var norm tierNorm
			var record map[string]string
			if norm, record, reason = readGlobalAttestation(installRoot()); reason == "" {
				reason = checkGlobalRecord(norm, record, os.Getenv("PATH"))
			}
		}
		if reason != "" {
			fmt.Fprintf(w.stderr, "add: warning: every command stays denied until this is fixed: %s\n", escapeHidden(reason))
		}
	}

	seg, err := w.pickSegment(cfg)
	if err != nil {
		return "", err
	}
	o, err := w.pickOption(seg, action, mode, cfg.stdinDefault, onFile)
	if err != nil {
		return "", err
	}

	merged, err := mergeRules(string(project.data), o.line())
	if err != nil {
		return "", err
	}
	after, _, err := parseTiers(string(global), merged, w.tier)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(w.stdout, "\nrule: %s\n", escapeHidden(o.line()))
	for _, n := range o.notes {
		fmt.Fprintf(w.stdout, "note: %s\n", escapeHidden(n))
	}
	if cmd := o.rule.tokens[0].text; strings.Contains(cmd, "/") && within(cmd, w.cwd) {
		fmt.Fprintln(w.stdout, "note: the command is inside this project, so the rule won't match in a checkout elsewhere")
	}
	fmt.Fprintln(w.stdout, "\nbefore:")
	w.preview(cfg)
	fmt.Fprintln(w.stdout, "\nafter:")
	w.preview(after)
	fmt.Fprintln(w.stdout)
	return o.line(), nil
}

// preview prints the whole command's result in the format of `shizo test`.
func (w addWizard) preview(cfg *config) {
	out, logs := decide(w.command, w.cwd, cfg, addEnviron())
	out.Reason = escapeHidden(out.Reason)
	for i := range logs {
		logs[i].Resolved, logs[i].Rule = escapeHidden(logs[i].Resolved), escapeHidden(logs[i].Rule)
		for j, a := range logs[i].Argv {
			logs[i].Argv[j] = escapeHidden(a)
		}
	}
	renderTest(w.stdout, out, logs)
}

// addEnviron is the hook's environment as it is inside the sandbox.
func addEnviron() environ {
	env := currentEnviron()
	env.sandboxed = true
	return env
}

// parseTiers loads both tiers' text like loadConfig, but without the
// root and attestation checks, which run only warns about, and lists the rules
// with their tier.
func parseTiers(global, project, projectPath string) (*config, []tierRule, error) {
	cfg := newConfig()
	if reason, ok := parseTier(cfg, global, tierScope{}); !ok {
		return nil, nil, errors.New("global tier: " + reason)
	}
	if cfg.sandboxMode == "" {
		return nil, nil, errors.New("global tier must declare a sandbox directive (nono or dangerously-none)")
	}
	if cfg.stdinDefault == "" {
		cfg.stdinDefault = verbAllow
	}
	fromGlobal := []int{len(cfg.denyRules), len(cfg.askRules), len(cfg.allowRules)}
	if reason, ok := parseTier(cfg, project, projectScope(cfg.projectTrust, projectPath)); !ok {
		return nil, nil, errors.New("project tier: " + reason)
	}
	var onFile []tierRule
	for i, rules := range [][]rule{cfg.denyRules, cfg.askRules, cfg.allowRules} {
		for j, r := range rules {
			tier := "project"
			if j < fromGlobal[i] {
				tier = "global"
			}
			onFile = append(onFile, tierRule{r, tier})
		}
	}
	return cfg, onFile, nil
}

// segment is one command of the command line.
type segment struct {
	argv     []string // with placeholders, as rules see it
	shown    string
	verdict  string // under the current rules
	resolved string
	stdinFed bool
	blocked  string // why no rule changes its verdict, "" if one can
}

// splitSegments lists the commands in command. An error means that no rule can
// change the result of the whole line.
func splitSegments(command, cwd string, cfg *config, env environ) ([]segment, error) {
	// What a rule allowing everything does not allow, no rule can.
	open := newConfig()
	open.sandboxMode, open.trusted, open.stdinDefault = cfg.sandboxMode, cfg.trusted, verbAllow
	open.allowRules = []rule{{action: verbAllow, tokens: []ruleToken{{kind: tokANY}}}}
	best, possible := decide(command, cwd, open, env)
	denied := func(cl cmdLog) bool { return cl.Decision == kindDeny.String() }
	if best.Kind == kindDeny && !slices.ContainsFunc(possible, denied) {
		return nil, errors.New("no rule can change this: " + best.Reason)
	}
	_, now := decide(command, cwd, cfg, env)

	f, err := syntax.NewParser(syntax.KeepComments(true)).Parse(strings.NewReader(command), "command")
	if err != nil {
		return nil, err
	}
	ex := extract(f)
	// These belong to no segment, and decide names a denied one instead.
	whole := writeDenial(ex.writes, hasCd(ex.commands), cwd, env.tmpdirs)
	if whole == "" && ex.hasExpansion && !slices.ContainsFunc(ex.commands, func(c extractedCmd) bool { return c.unresolvable || c.hasAssign }) {
		whole = expansionReason
	}
	if whole != "" {
		return nil, errors.New("no rule can change this: " + whole)
	}
	// decide logs the same commands in the same order, minus the empty ones.
	cmds := slices.DeleteFunc(ex.commands, func(c extractedCmd) bool {
		return len(c.argv) == 0 && !c.hasAssign && !c.stdinCompound
	})
	if len(cmds) != len(possible) || len(cmds) != len(now) {
		return nil, errors.New("cannot tell the segments of this command apart")
	}
	var segs []segment
	for i, c := range cmds {
		s := segment{argv: c.argv, shown: strings.Join(possible[i].Argv, " "),
			verdict: now[i].Decision, resolved: possible[i].Resolved, stdinFed: c.stdinFed}
		if s.shown == "" {
			s.shown = "<assignment>"
		}
		switch {
		case denied(possible[i]):
			s.blocked = possible[i].reasons[0].text
		case s.resolved == "builtin":
			s.blocked = "safe builtin, always allowed without a rule"
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return nil, errors.New("there is no command here that needs a rule")
	}
	return segs, nil
}

func (w addWizard) pickSegment(cfg *config) (segment, error) {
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
			items[i].disabled = true
			items[i].text += "   (" + s.blocked + ")"
		}
	}
	if len(blocked) == len(segs) {
		return segment{}, w.refuse("no rule can change this", blocked)
	}
	if len(segs) == 1 {
		return segs[0], nil
	}
	i, err := w.ask("Add a rule for which command?", items)
	if err != nil {
		return segment{}, err
	}
	return segs[i], nil
}

// pickOption asks for the verb, the match mode, the flag, and the prefix,
// offering only answers that still lead to a rule with an effect.
func (w addWizard) pickOption(s segment, action, mode, stdinDefault string, onFile []tierRule) (option, error) {
	opts, err := w.usableOptions(s, action, mode, onFile)
	if err != nil {
		return option{}, err
	}
	if action == "" {
		if opts, err = w.narrow("What should the rule do?", opts, func(o option) string { return o.rule.action }, verbLabel); err != nil {
			return option{}, err
		}
	}
	if opts[0].rule.action == verbAllow && s.stdinFed && stdinDefault != verbAllow {
		fmt.Fprintf(w.stdout, "note: this command reads stdin, so it is still %s because of the global `stdin %s`\n",
			map[string]string{verbAsk: "asked", verbDeny: "denied"}[stdinDefault], stdinDefault)
	}
	if mode == "" {
		if opts, err = w.narrow("Match how?", opts, func(o option) string { return o.mode }, modeLabel); err != nil {
			return option{}, err
		}
	}
	if opts[0].mode == modeHAS {
		label := func(o option) string { return flagLabel(o.flag, s.argv) }
		if opts, err = w.narrow("Which flag?", opts, func(o option) string { return o.flag }, label); err != nil {
			return option{}, err
		}
	}
	if opts[0].mode != modeExact {
		if opts, err = w.narrow("Match which prefix?", opts, option.line, option.label); err != nil {
			return option{}, err
		}
	}
	return opts[0], nil
}

// maxAddArgs bounds the options, whose size grows with the cube of the arguments.
const maxAddArgs = 100

// usableOptions lists the rules for s that would change something, at least
// one. An empty action or mode allows every one.
func (w addWizard) usableOptions(s segment, action, mode string, onFile []tierRule) ([]option, error) {
	if len(s.argv)-1 > maxAddArgs {
		return nil, fmt.Errorf("the command has more than %d arguments; write its rule with 'shizo edit'", maxAddArgs)
	}
	cmd := s.argv[0]
	if strings.Contains(cmd, "/") {
		cmd = s.resolved // a rule cannot hold a relative path
	}
	if _, ok := quoteLiteral(cmd); !ok {
		return nil, errors.New("a rule cannot hold this command's path: " + cmd)
	}
	var opts []option
	var blockers []string
	for _, verb := range []string{verbAllow, verbAsk, verbDeny} {
		if action != "" && action != verb {
			continue
		}
		for _, o := range ruleOptions(verb, cmd, s.argv) {
			if mode != "" && mode != o.mode {
				continue
			}
			if o = assess(o, onFile); o.covered == nil {
				opts = append(opts, o)
			} else if b := o.covered.tier + ": " + renderRule(o.covered.rule); !slices.Contains(blockers, b) {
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

// narrow asks for one property of the options and returns those that have it.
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
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(opts, func(o option) bool { return of(o) != values[i] }), nil
}

func verbLabel(o option) string {
	what := map[string]string{verbAllow: "run it without asking", verbAsk: "always ask first", verbDeny: "never run it"}
	return fmt.Sprintf("%-5s  %s", o.rule.action, what[o.rule.action])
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

// flagLabel tells `--x` from `--x=1` when argv has the latter.
func flagLabel(flag string, argv []string) string {
	if slices.ContainsFunc(argv[1:], func(a string) bool { return strings.HasPrefix(a, flag+"=") }) {
		return flag + "   (any value)"
	}
	return flag
}

// label is the option in a menu: the rule without its verb, and its notes.
func (o option) label() string {
	s := renderTokens(o.rule)
	if len(o.notes) > 0 {
		s += "   (" + strings.Join(o.notes, "; ") + ")"
	}
	return s
}

// refuse prints why there is nothing to add.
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
