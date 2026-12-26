package main

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type OutcomeKind int

const (
	kindAllow OutcomeKind = iota
	kindUndecided
	kindAsk
	kindDeny
)

func (k OutcomeKind) String() string {
	return map[OutcomeKind]string{kindAllow: verbAllow, kindUndecided: verbAsk, kindAsk: verbAsk, kindDeny: verbDeny}[k]
}

type Outcome struct {
	Kind   OutcomeKind
	Reason string
}

const defaultDenyReason = "this project denies unmatched commands; " +
	"use an allowed command, or continue without it and tell the user at the end"

type cmdLog struct {
	Argv     []string `json:"argv"`
	Resolved string   `json:"resolved,omitempty"`
	Decision string   `json:"decision"`
	Rule     string   `json:"rule,omitempty"`
	StdinFed bool     `json:"stdin_fed,omitempty"`

	cmd     extractedCmd
	kind    OutcomeKind
	reasons []segmentReason
}

func (cl cmdLog) tokens() []string { return cl.cmd.argv }

func (cl cmdLog) reason() string { return joinReasons([]cmdLog{cl}, cl.kind) }

const heredocReason = "here-documents are not allowed (bash may end one earlier than the parser and run the rest); " +
	"pass multi-line text as a quoted argument, or write it to a file with the harness's file tool and pass the file (git commit -F FILE)"

func decide(command, cwd string, cfg *config, env environ) (Outcome, []cmdLog) {
	if cfg.denyAll {
		return Outcome{kindDeny, cfg.denyReason}, nil
	}
	if cfg.sandboxMode == "dangerously-none" {
		env.probe = nil
	} else if !env.sandboxed {
		return Outcome{kindDeny, "sandbox gate: rules require 'sandbox nono' but NONO_CAP_FILE is unset"}, nil
	}
	ex, reason := analyze(command)
	if reason != "" {
		return Outcome{kindDeny, reason}, nil
	}

	kind := kindAllow
	var logs []cmdLog
	// A loop re-runs an earlier `./x` after a later `cd` (docs/EVALUATION.md step 10).
	cdPresent := hasCd(ex.commands)
	for _, cmd := range ex.commands {
		cl := cmdLog{Argv: displayArgv(cmd.argv), StdinFed: cmd.stdinFed, cmd: cmd}
		cl.decide(cfg, cwd, env, cdPresent)
		kind = max(kind, cl.kind)
		logs = append(logs, cl)
	}

	reason = joinReasons(logs, kind)
	if kind != kindDeny {
		if denied := cmp.Or(ex.writeDenial(cwd, env.tmpdirs), ex.expansionDenial()); denied != "" {
			kind, reason = kindDeny, denied
		}
	}
	return Outcome{kind, cmp.Or(reason, "all commands allowed")}, logs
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

func denialOutsideSegments(command, cwd string, env environ) string {
	ex, _ := analyze(command)
	denied := ex.writeDenial(cwd, env.tmpdirs)
	if !slices.ContainsFunc(ex.commands, func(c extractedCmd) bool { return c.unresolvable || c.hasAssign }) {
		denied = cmp.Or(denied, ex.expansionDenial())
	}
	return denied
}

type segmentReason struct{ text, reason string }

func (cl *cmdLog) settle(kind OutcomeKind, reasons ...segmentReason) {
	cl.kind, cl.Decision, cl.reasons = kind, kind.String(), reasons
}

func (cl *cmdLog) deny(text string) { cl.settle(kindDeny, segmentReason{text: text}) }

func joinReasons(logs []cmdLog, kind OutcomeKind) string {
	var parts []string
	seenText, seenReason := map[string]bool{}, map[string]bool{}
	for _, cl := range logs {
		if cl.Decision != kind.String() {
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

func ruleReasons(prefix string, matched []rule) []segmentReason {
	var out []segmentReason
	for i, r := range matched {
		if i == 0 || r.reason != "" {
			out = append(out, segmentReason{prefix + r.text, r.reason})
		}
	}
	return out
}

func (cl *cmdLog) decide(cfg *config, cwd string, env environ, cdPresent bool) {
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
	case uncondDeny[base]:
		cl.deny("command '" + base + "' is unconditionally denied")
		return
	case cdPresent && strings.ContainsRune(name, '/') && !filepath.IsAbs(name):
		cl.deny("relative command path denied because 'cd' changes the resolution base: " + name)
		return
	}

	res := resolveCommand(name, cfg.trusted, cwd, env.path, env.probe)
	switch {
	case res.builtin && builtinAssigns(cmd.argv, cmd.globbed):
		cl.deny("builtin may assign a variable later commands inherit: " + shown)
	case res.builtin:
		cl.Resolved = "builtin"
		cl.settle(kindAllow)
	case res.err != "":
		cl.deny(res.err)
	default:
		cl.Resolved = res.path
		cl.applyRules(cfg, shown)
	}
}

func (cl *cmdLog) applyRules(cfg *config, shown string) {
	for _, verb := range verbsByPrecedence {
		var matched []rule
		for _, r := range cfg.rules[verb] {
			if r.applies(cl.cmd.argv, cl.Resolved, cl.cmd.stdinFed) {
				matched = append(matched, r)
			}
		}
		if len(matched) == 0 {
			continue
		}
		cl.Rule = matched[0].text
		downgrade := segmentReason{text: "stdin-fed command downgraded by stdin directive: " + shown}
		switch {
		case verb == verbDeny:
			cl.settle(kindDeny, ruleReasons("denied by rule: ", matched)...)
		case verb == verbAsk:
			cl.settle(kindAsk, ruleReasons("ask rule: ", matched)...)
		case cl.cmd.stdinFed && cfg.stdinDefault == verbDeny:
			cl.settle(kindDeny, downgrade)
		case cl.cmd.stdinFed && cfg.stdinDefault == verbAsk:
			cl.settle(kindAsk, downgrade)
		default:
			cl.settle(kindAllow)
		}
		return
	}
	unmatched := segmentReason{text: "no rule matches: " + shown}
	if cfg.unmatchedVerb == verbDeny {
		unmatched.reason = defaultDenyReason
		cl.settle(kindDeny, unmatched)
		return
	}
	cl.settle(kindUndecided, unmatched)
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

func within(path, base string) bool {
	if base == "" {
		return false
	}
	base = filepath.Clean(base)
	return path == base || strings.HasPrefix(path, base+string(os.PathSeparator))
}
