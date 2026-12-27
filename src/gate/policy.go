package gate

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type OutcomeKind int

const (
	KindDeny OutcomeKind = iota
	KindAsk
	KindUndecided
	KindAllow
)

func (k OutcomeKind) String() string {
	switch k {
	case KindAllow:
		return VerbAllow
	case KindUndecided, KindAsk:
		return VerbAsk
	}
	return VerbDeny
}

func (k OutcomeKind) Denies() bool { return k.String() == VerbDeny }

func (k OutcomeKind) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

type Outcome struct {
	Kind   OutcomeKind
	Reason string
}

const defaultDenyReason = "this project denies unmatched commands; " +
	"use an allowed command, or continue without it and tell the user at the end"

type CmdLog struct {
	Argv     []string    `json:"argv"`
	Resolved string      `json:"resolved,omitempty"`
	Kind     OutcomeKind `json:"decision"`
	Rule     string      `json:"rule,omitempty"`
	StdinFed bool        `json:"stdin_fed,omitempty"`

	cmd     extractedCmd
	reasons []segmentReason
}

func (cl CmdLog) Tokens() []string { return cl.cmd.argv }

func (cl CmdLog) Reason() string { return joinReasons([]CmdLog{cl}, cl.Kind) }

const heredocReason = "here-documents are not allowed (bash may end one earlier than the parser and run the rest); " +
	"pass multi-line text as a quoted argument, or write it to a file with the harness's file tool and pass the file (git commit -F FILE)"

func Decide(command, cwd string, p *Policy, env Environ) (Outcome, []CmdLog) {
	if p.denyAll {
		return Outcome{KindDeny, p.denyReason}, nil
	}
	if p.SandboxMode == "dangerously-none" {
		env.probe = nil
	} else if !env.sandboxed {
		return Outcome{KindDeny, "sandbox gate: rules require 'sandbox nono' but NONO_CAP_FILE is unset"}, nil
	}
	ex, reason := analyze(command)
	if reason != "" {
		return Outcome{KindDeny, reason}, nil
	}

	kind := KindAllow
	var logs []CmdLog
	// A loop re-runs an earlier `./x` after a later `cd` (docs/EVALUATION.md step 10).
	cdPresent := hasCd(ex.commands)
	for _, cmd := range ex.commands {
		cl := CmdLog{Argv: displayArgv(cmd.argv), StdinFed: cmd.stdinFed, cmd: cmd}
		cl.decide(p, cwd, env, cdPresent)
		kind = min(kind, cl.Kind)
		logs = append(logs, cl)
	}

	reason = joinReasons(logs, kind)
	if kind != KindDeny {
		if denied := cmp.Or(ex.writeDenial(cwd, env.tmpdirs), ex.expansionDenial()); denied != "" {
			kind, reason = KindDeny, denied
		}
	}
	if kind == KindAllow {
		reason = "all commands allowed"
	}
	return Outcome{kind, reason}, logs
}

func BestCase(command, cwd string, p *Policy, env Environ) (logs []CmdLog, hopeless string) {
	open := *p
	open.StdinDefault, open.unmatchedVerb = "", ""
	open.Rules = Rules{VerbAllow: {NewRule(VerbAllow, nil, RuleToken{Kind: TokenANY})}}
	best, logs := Decide(command, cwd, &open, env)
	if best.Kind == KindDeny && len(logs) == 0 {
		return logs, best.Reason
	}
	return logs, denialOutsideSegments(command, cwd, env)
}

func analyze(command string) (ex extraction, deny string) {
	f, err := syntax.NewParser(syntax.KeepComments(true)).Parse(strings.NewReader(command), "command")
	if err != nil {
		return ex, "parse error: " + err.Error()
	}
	ex = extract(f)
	mismatch := boundaryMismatch(command, f)
	switch {
	case ex.hasFuncDecl:
		return ex, "function declarations are not allowed (a function may shadow a trusted name)"
	case ex.hasHeredoc:
		return ex, heredocReason
	case mismatch != "":
		return ex, mismatch + " is not allowed (bash may end it earlier and run the rest)"
	case slices.ContainsFunc(ex.funsubs, func(x *syntax.CmdSubst) bool { return !plainFunsub(command, x) }):
		return ex, "'${ …; }' may only hold a single line without quotes, escapes, comments, heredocs, or '}' (shells disagree on where it ends)"
	case ex.envMutation != "":
		return ex, "'" + ex.envMutation + "' is not allowed (it may change the environment of later commands)"
	}
	return ex, ""
}

func denialOutsideSegments(command, cwd string, env Environ) string {
	ex, _ := analyze(command)
	denied := ex.writeDenial(cwd, env.tmpdirs)
	if !slices.ContainsFunc(ex.commands, func(c extractedCmd) bool { return c.unresolvable || c.hasAssign }) {
		denied = cmp.Or(denied, ex.expansionDenial())
	}
	return denied
}

type segmentReason struct{ text, reason string }

func (cl *CmdLog) settle(kind OutcomeKind, reasons ...segmentReason) {
	cl.Kind, cl.reasons = kind, reasons
}

func (cl *CmdLog) deny(text string) { cl.settle(KindDeny, segmentReason{text: text}) }

func joinReasons(logs []CmdLog, kind OutcomeKind) string {
	var parts []string
	seenText, seenReason := map[string]bool{}, map[string]bool{}
	for _, cl := range logs {
		if cl.Kind.String() != kind.String() {
			continue
		}
		for _, r := range cl.reasons {
			part := r.text
			if r.reason != "" && !seenReason[r.reason] {
				seenReason[r.reason] = true
				part += " — " + r.reason
			} else if seenText[r.text] {
				continue
			}
			seenText[r.text] = true
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "; ")
}

func ruleReasons(prefix string, matched []Rule) []segmentReason {
	var out []segmentReason
	for i, r := range matched {
		if i == 0 || r.Reason != "" {
			out = append(out, segmentReason{prefix + r.Text, r.Reason})
		}
	}
	return out
}

func (cl *CmdLog) decide(p *Policy, cwd string, env Environ, cdPresent bool) {
	cmd, shown := cl.cmd, strings.Join(cl.Argv, " ")
	switch {
	case cmd.stdinCompound:
		cl.deny("stdin feeds a compound command; the receiving command is not statically identifiable")
		return
	case cmd.unresolvable:
		cl.deny("unresolvable word (parameter/arithmetic/brace expansion or $'\\…' escape) in: " + shown)
		return
	case cmd.hasAssign:
		cl.deny("assignment prefix or bare assignment is not allowed: " + shown)
		return
	}

	name := cmd.argv[0]
	base := filepath.Base(name)
	switch {
	case name == substToken:
		cl.deny("command name is not statically resolvable")
		return
	case IsUncondDenied(name):
		cl.deny("command '" + base + "' is unconditionally denied")
		return
	case cdPresent && strings.ContainsRune(name, '/') && !filepath.IsAbs(name):
		cl.deny("relative command path denied because 'cd' changes the resolution base: " + name)
		return
	}

	res := resolveCommand(name, p.Trusted, cwd, env.path, env.probe)
	switch {
	case res.builtin && builtinAssigns(cmd.argv, cmd.globbed):
		cl.deny("builtin may assign a variable later commands inherit: " + shown)
	case res.builtin:
		cl.Resolved = "builtin"
		cl.settle(KindAllow)
	case res.err != "":
		cl.deny(res.err)
	default:
		cl.Resolved = res.path
		cl.applyRules(p, shown)
	}
}

func (cl *CmdLog) applyRules(p *Policy, shown string) {
	for _, verb := range verbsByPrecedence {
		var matched []Rule
		for _, r := range p.Rules[verb] {
			if r.applies(cl.cmd.argv, cl.Resolved, cl.cmd.stdinFed) {
				matched = append(matched, r)
			}
		}
		if len(matched) == 0 {
			continue
		}
		cl.Rule = matched[0].Text
		downgrade := segmentReason{text: "stdin-fed command downgraded by stdin directive: " + shown}
		switch {
		case verb == VerbDeny:
			cl.settle(KindDeny, ruleReasons("denied by rule: ", matched)...)
		case verb == VerbAsk:
			cl.settle(KindAsk, ruleReasons("ask rule: ", matched)...)
		case cl.cmd.stdinFed && p.StdinDefault == VerbDeny:
			cl.settle(KindDeny, downgrade)
		case cl.cmd.stdinFed && p.StdinDefault == VerbAsk:
			cl.settle(KindAsk, downgrade)
		default:
			cl.settle(KindAllow)
		}
		return
	}
	unmatched := segmentReason{text: "no rule matches: " + shown}
	if p.unmatchedVerb == VerbDeny {
		unmatched.reason = defaultDenyReason
		cl.settle(KindDeny, unmatched)
		return
	}
	cl.settle(KindUndecided, unmatched)
}

func hasCd(cmds []extractedCmd) bool {
	return slices.ContainsFunc(cmds, func(c extractedCmd) bool { return len(c.argv) > 0 && c.argv[0] == "cd" })
}

func (ex extraction) writeDenial(cwd string, tmpdirs []string) string {
	for _, w := range ex.writes {
		switch {
		case hasCd(ex.commands):
			return "write redirect denied because 'cd' changes the containment base"
		case w.unverifiable:
			return "write redirect target is not statically resolvable"
		case !contained(w.target, cwd, tmpdirs):
			return "write redirect escapes the allowed directories: " + w.target
		}
	}
	return ""
}

func (ex extraction) expansionDenial() string {
	if ex.hasExpansion {
		return "parameter or arithmetic expansion is not allowed in any word; `${X:=v}`/`$((X=v))` may assign"
	}
	return ""
}

func contained(target, cwd string, tmpdirs []string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		return true
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(cwd, target)
	}
	target = filepath.Clean(target)
	return within(target, cwd) || slices.ContainsFunc(tmpdirs, func(dir string) bool { return within(target, dir) })
}
