package main

import (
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
	switch k {
	case kindDeny:
		return "deny"
	case kindAsk, kindUndecided:
		return "ask"
	default:
		return "allow"
	}
}

type Outcome struct {
	Kind   OutcomeKind
	Reason string
}

func escalate(cur, cand Outcome) Outcome {
	if cand.Kind > cur.Kind {
		return cand
	}
	return cur
}

type environ struct {
	path      string
	tmpdirs   []string
	sandboxed bool
	probe     pathProbe
}

const heredocReason = "here-documents are not allowed (bash may end one earlier than the parser and run the rest); " +
	"pass multi-line text as a quoted argument, or write it to a file with the harness's file tool and pass the file (git commit -F FILE)"

const expansionReason = "parameter or arithmetic expansion is not allowed in any word; `${X:=v}`/`$((X=v))` may assign"

func decide(command, cwd string, cfg *config, env environ) (Outcome, []cmdLog) {
	if cfg.denyAll {
		return Outcome{kindDeny, cfg.denyReason}, nil
	}

	if cfg.sandboxMode != "dangerously-none" && !env.sandboxed {
		return Outcome{kindDeny, "sandbox gate: rules require 'sandbox nono' but NONO_CAP_FILE is unset"}, nil
	}

	f, err := syntax.NewParser(syntax.KeepComments(true)).Parse(strings.NewReader(command), "command")
	if err != nil {
		return Outcome{kindDeny, "parse error: " + err.Error()}, nil
	}

	ex := extract(f)
	if ex.hasFuncDecl {
		return Outcome{kindDeny, "function declarations are not allowed (a function may shadow a trusted name)"}, nil
	}
	if ex.hasHeredoc {
		return Outcome{kindDeny, heredocReason}, nil
	}
	if m := boundaryMismatch(command, f); m != "" {
		return Outcome{kindDeny, m + " is not allowed (bash may end it earlier and run the rest)"}, nil
	}
	for _, x := range ex.funsubs {
		if !plainFunsub(command, x) {
			return Outcome{kindDeny, "'${ …; }' may only hold a single line without quotes, escapes, comments, heredocs, or '}' (shells disagree on where it ends)"}, nil
		}
	}
	if ex.envMutation != "" {
		return Outcome{kindDeny, "'" + ex.envMutation + "' is not allowed (it may change the environment of later commands)"}, nil
	}

	out := Outcome{kindAllow, "all commands allowed"}

	var logs []cmdLog

	// A loop re-runs an earlier `./x` after a later `cd` (docs/EVALUATION.md step 10).
	cdPresent := hasCd(ex.commands)

	for _, cmd := range ex.commands {
		cl := cmdLog{Argv: displayArgv(cmd.argv), StdinFed: cmd.stdinFed}
		disp := strings.Join(cl.Argv, " ")

		switch {
		case cmd.stdinCompound:
			cl.deny(&out, "stdin feeds a compound command; the receiving command is not statically identifiable")
		case cmd.unresolvable:
			cl.deny(&out, "unresolvable word (parameter/arithmetic/brace expansion or $'\\…' escape) in: "+disp)
		case cmd.hasAssign:
			cl.deny(&out, "assignment prefix or bare assignment is not allowed: "+disp)
		case len(cmd.argv) == 0:
		default:
			decideCommand(cmd, cfg, cwd, env, &cl, cdPresent, &out)
		}
		if cl.Decision != "" || len(cmd.argv) > 0 {
			logs = append(logs, cl)
		}
	}

	if reason := writeDenial(ex.writes, cdPresent, cwd, env.tmpdirs); reason != "" {
		out = escalate(out, Outcome{kindDeny, reason})
	}

	if ex.hasExpansion {
		out = escalate(out, Outcome{kindDeny, expansionReason})
	}

	if reason := joinReasons(logs, out.Kind); reason != "" {
		out.Reason = reason
	}
	return out, logs
}

type segmentReason struct{ text, reason string }

func (cl *cmdLog) settle(out *Outcome, kind OutcomeKind, reasons ...segmentReason) {
	cl.Decision = kind.String()
	cl.reasons = reasons
	*out = escalate(*out, Outcome{kind, reasons[0].text})
}

func (cl *cmdLog) deny(out *Outcome, text string) {
	cl.settle(out, kindDeny, segmentReason{text: text})
}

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

func decideCommand(cmd extractedCmd, cfg *config, cwd string, env environ,
	cl *cmdLog, cdPresent bool, out *Outcome) {

	name := cmd.argv[0]
	if name == substToken || name == varToken {
		cl.deny(out, "command name is not statically resolvable")
		return
	}
	base := filepath.Base(name)

	if uncondDeny[base] {
		cl.deny(out, "command '"+base+"' is unconditionally denied")
		return
	}

	if cdPresent && strings.ContainsRune(name, '/') && !filepath.IsAbs(name) {
		cl.deny(out, "relative command path denied because 'cd' changes the resolution base: "+name)
		return
	}

	probe := env.probe
	if cfg.sandboxMode == "dangerously-none" {
		probe = nil
	}
	res := resolveCommand(name, cfg.trusted, cwd, env.path, probe)
	if res.builtin {
		if builtinAssigns(cmd.argv, cmd.globbed) {
			cl.deny(out, "builtin may assign a variable later commands inherit: "+strings.Join(cl.Argv, " "))
			return
		}
		cl.Decision = kindAllow.String()
		cl.Resolved = "builtin"
		return
	}
	if res.err != "" {
		cl.deny(out, res.err)
		return
	}
	cl.Resolved = res.path

	if rs := matchAll(cmd.argv, res.path, cmd.stdinFed, cfg.denyRules); len(rs) > 0 {
		cl.Rule = rs[0].text
		cl.settle(out, kindDeny, ruleReasons("denied by rule: ", rs)...)
		return
	}
	if rs := matchAll(cmd.argv, res.path, cmd.stdinFed, cfg.askRules); len(rs) > 0 {
		cl.Rule = rs[0].text
		cl.settle(out, kindAsk, ruleReasons("ask rule: ", rs)...)
		return
	}
	if rs := matchAll(cmd.argv, res.path, cmd.stdinFed, cfg.allowRules); len(rs) > 0 {
		cl.Rule = rs[0].text
		if cmd.stdinFed {
			switch cfg.stdinDefault {
			case verbDeny:
				cl.deny(out, "stdin-fed command downgraded by stdin directive: "+strings.Join(cl.Argv, " "))
				return
			case verbAsk:
				cl.settle(out, kindAsk, segmentReason{text: "stdin-fed command downgraded by stdin directive: " + strings.Join(cl.Argv, " ")})
				return
			}
		}
		cl.Decision = kindAllow.String()
		return
	}
	cl.settle(out, kindUndecided, segmentReason{text: "no rule matches: " + strings.Join(cl.Argv, " ")})
}

func matchAll(argv []string, resolved string, stdinFed bool, rules []rule) []rule {
	var out []rule
	for _, r := range rules {
		if matchRule(argv, resolved, stdinFed, r) {
			out = append(out, r)
		}
	}
	return out
}

func hasCd(cmds []extractedCmd) bool {
	return slices.ContainsFunc(cmds, func(c extractedCmd) bool { return len(c.argv) > 0 && c.argv[0] == "cd" })
}

func writeDenial(writes []writeRedirect, cdPresent bool, cwd string, tmpdirs []string) string {
	for _, w := range writes {
		switch {
		case cdPresent:
			return "write redirect denied because 'cd' changes the containment base"
		case w.unverifiable:
			return "write redirect target is not statically resolvable"
		case !contained(w.target, cwd, tmpdirs):
			return "write redirect escapes the allowed directories: " + w.target
		}
	}
	return ""
}

func contained(target, cwd string, tmpdirs []string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		return true
	}
	abs := target
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, abs)
	}
	abs = filepath.Clean(abs)
	for _, b := range append([]string{cwd}, tmpdirs...) {
		if within(abs, b) {
			return true
		}
	}
	return false
}

func within(path, base string) bool {
	if base == "" {
		return false
	}
	base = filepath.Clean(base)
	return path == base || strings.HasPrefix(path, base+string(os.PathSeparator))
}
