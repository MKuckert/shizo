package main

import (
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Placeholders for words whose runtime value is not statically knowable.
// NUL-prefixed so they can never collide with a real literal token.
const (
	substToken = "\x00subst" // CmdSubst / ProcSubst present in the word
	varToken   = "\x00var"   // ParamExp / ArithmExp present in the word
)

// displayToken maps the internal placeholders to human-readable forms for logs.
func displayToken(t string) string {
	switch t {
	case substToken:
		return "<subst>"
	case varToken:
		return "<var>"
	default:
		return t
	}
}

func displayArgv(argv []string) []string {
	out := make([]string, len(argv))
	for i, t := range argv {
		out[i] = displayToken(t)
	}
	return out
}

// extractedCmd is one simple command (CallExpr) found anywhere in the tree.
type extractedCmd struct {
	argv          []string // resolved tokens; opaque->substToken, unresolvable->varToken
	unresolvable  bool     // §2 step 7: ParamExp/ArithmExp in an argv word
	hasAssign     bool     // §2 step 8: assignment prefix or bare assignment
	stdinFed      bool     // stdin redirect (<, <<, <<<, <>) or pipe RHS
	stdinCompound bool     // pipe/redirect feeds a compound (non-CallExpr) sink
}

// writeRedirect is a write-target redirection collected for containment (§2 step 12).
type writeRedirect struct {
	target       string // resolved literal target ("" if unverifiable)
	unverifiable bool   // ParamExp/CmdSubst in the target -> deny
}

type extraction struct {
	commands    []extractedCmd
	writes      []writeRedirect
	hasFuncDecl bool // §2 step 5: a FuncDecl anywhere -> deny
	// §2 step 8: syntax that assigns a variable later segments inherit
	// (export, let, ((…)), for, coproc, {fd}>, …), by display name -> deny
	envMutation []string
	// §2 step 7: a ParamExp/ArithmExp in any word — argv, [[ ]] operand, case
	// subject/pattern, loop word list, redirect target, heredoc body -> deny
	hasExpansion bool
}

// extract walks the whole AST (into FuncDecl bodies, subshells, loops, if/case,
// CmdSubst, ProcSubst) collecting every CallExpr and every write Redirect.
func extract(f *syntax.File) extraction {
	var ex extraction
	stdinSet := map[*syntax.CallExpr]bool{}     // CallExprs that receive stdin
	compoundSink := map[*syntax.CallExpr]bool{} // CallExprs inside a compound stdin sink

	// Pre-walk: mark stdin-fed commands from pipes and redirects.
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.BinaryCmd:
			if x.Op == syntax.Pipe || x.Op == syntax.PipeAll {
				markStdinSink(x.Y, stdinSet, compoundSink)
			}
		case *syntax.Stmt:
			for _, r := range x.Redirs {
				if isStdinRedirect(r) && x.Cmd != nil {
					markStdinSinkCmd(x.Cmd, stdinSet, compoundSink)
				}
			}
		}
		return true
	})

	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			ex.hasFuncDecl = true
		case *syntax.DeclClause:
			ex.envMutation = append(ex.envMutation, x.Variant.Value)
		case *syntax.LetClause:
			ex.envMutation = append(ex.envMutation, "let")
		case *syntax.ArithmCmd:
			ex.envMutation = append(ex.envMutation, "((…))")
		case *syntax.CoprocClause:
			ex.envMutation = append(ex.envMutation, "coproc")
		case *syntax.ForClause:
			// `for`/`select` assign the loop variable; a C-style header is arithmetic.
			name := "for"
			if x.Select {
				name = "select"
			}
			ex.envMutation = append(ex.envMutation, name)
		case *syntax.BinaryTest:
			if isArithmTestOp(x.Op) {
				ex.envMutation = append(ex.envMutation, testLabel(x.Op))
			}
		case *syntax.UnaryTest:
			if x.Op == syntax.TsVarSet || x.Op == syntax.TsRefVar {
				ex.envMutation = append(ex.envMutation, testLabel(x.Op))
			}
		case *syntax.ParamExp, *syntax.ArithmExp:
			ex.hasExpansion = true
		case *syntax.CallExpr:
			ex.commands = append(ex.commands, buildCmd(x, stdinSet, compoundSink))
		case *syntax.Redirect:
			if x.N != nil && strings.HasPrefix(x.N.Value, "{") {
				// `{NAME}>file` stores the allocated fd number in NAME
				ex.envMutation = append(ex.envMutation, "{varname} redirect")
			}
			if w, ok := classifyRedirect(x); ok {
				ex.writes = append(ex.writes, w)
			}
		}
		return true
	})
	return ex
}

func testLabel(op fmt.Stringer) string { return "[[ " + op.String() + " ]]" }

// isArithmTestOp reports whether a [[ ]] binary operator evaluates both
// operands as arithmetic expressions (which may assign: `[[ X=1 -eq 1 ]]`).
func isArithmTestOp(op syntax.BinTestOperator) bool {
	switch op {
	case syntax.TsEql, syntax.TsNeq, syntax.TsLeq, syntax.TsGeq, syntax.TsLss, syntax.TsGtr:
		return true
	}
	return false
}

func buildCmd(c *syntax.CallExpr, stdinSet, compoundSink map[*syntax.CallExpr]bool) extractedCmd {
	cmd := extractedCmd{
		hasAssign:     len(c.Assigns) > 0,
		stdinFed:      stdinSet[c],
		stdinCompound: compoundSink[c],
	}
	for i, w := range c.Args {
		// argv[0] keeps its backslashes so `\g\i\t` still fails to resolve
		// and denies; arguments are de-escaped so deny rules see real tokens.
		text, kind := resolveWord(w, i > 0)
		switch kind {
		case kindUnresolvable:
			cmd.unresolvable = true
			cmd.argv = append(cmd.argv, varToken)
		case kindOpaque:
			cmd.argv = append(cmd.argv, substToken)
		default:
			cmd.argv = append(cmd.argv, text)
		}
	}
	return cmd
}

// isStdinRedirect reports whether r redirects fd 0 into the command.
func isStdinRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.RdrInOut:
		// fd 0 when N is nil (implicit) or explicitly "0"
		return r.N == nil || r.N.Value == "0"
	}
	return false
}

// markStdinSink marks the right-hand side of a pipe as stdin-fed. If the sink
// is a compound command (not a CallExpr), all CallExprs inside it are marked
// as stdinCompound.
func markStdinSink(stmt *syntax.Stmt, stdinSet, compoundSink map[*syntax.CallExpr]bool) {
	if stmt == nil || stmt.Cmd == nil {
		return
	}
	markStdinSinkCmd(stmt.Cmd, stdinSet, compoundSink)
}

func markStdinSinkCmd(cmd syntax.Command, stdinSet, compoundSink map[*syntax.CallExpr]bool) {
	if ce, ok := cmd.(*syntax.CallExpr); ok {
		stdinSet[ce] = true
		return
	}
	// Compound sink: subshell, block, while, if, etc. — mark all inner
	// CallExprs so decide() can deny them.
	syntax.Walk(cmd, func(n syntax.Node) bool {
		if ce, ok := n.(*syntax.CallExpr); ok {
			compoundSink[ce] = true
		}
		return true
	})
}

func classifyRedirect(r *syntax.Redirect) (writeRedirect, bool) {
	if !isWriteOp(r.Op) {
		return writeRedirect{}, false
	}
	text, kind := resolveWord(r.Word, true)
	if kind != kindLiteral {
		// ParamExp/CmdSubst target: cannot verify containment -> deny.
		return writeRedirect{unverifiable: true}, true
	}
	return writeRedirect{target: text}, true
}

// isWriteOp reports whether the operator creates/truncates/appends a file target.
// Fd duplication (<& >&) and heredocs/reads carry no containable file target.
func isWriteOp(op syntax.RedirOperator) bool {
	switch op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob,
		syntax.RdrAll, syntax.RdrAllClob, syntax.AppAll, syntax.AppAllClob,
		syntax.RdrInOut:
		return true
	}
	return false
}

type wordKind int

const (
	kindLiteral      wordKind = iota // fully static text
	kindOpaque                       // CmdSubst/ProcSubst present (inner cmds checked separately)
	kindUnresolvable                 // ParamExp/ArithmExp present -> not knowable at parse time
)

func maxKind(a, b wordKind) wordKind {
	if b > a {
		return b
	}
	return a
}

// resolveWord flattens a Word to literal text (§2 step 6), reporting how
// resolvable it is. Unresolvable dominates opaque dominates literal.
func resolveWord(w *syntax.Word, unescape bool) (string, wordKind) {
	var text string
	kind := kindLiteral
	for _, p := range w.Parts {
		t, k := resolvePart(p, unescape, false)
		text += t
		kind = maxKind(kind, k)
	}
	return text, kind
}

// unescapeLit applies shell backslash removal to a Lit value so that argv
// tokens match what the shell will actually pass (§2 step 6). Without this a
// deny rule is evadable by spelling the flag `--ha\rd`. Unquoted, a backslash
// preserves the next character literally; inside double quotes it is special
// only before $ ` " \ and newline. A trailing backslash-newline is a line
// continuation and disappears in both contexts.
func unescapeLit(s string, inDquote bool) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		next := s[i+1]
		if next == '\n' { // line continuation: both bytes vanish
			i++
			continue
		}
		if inDquote && !strings.ContainsRune("$`\"\\", rune(next)) {
			b.WriteByte(s[i]) // backslash is literal here
			continue
		}
		b.WriteByte(next)
		i++
	}
	return b.String()
}

func resolvePart(p syntax.WordPart, unescape, inDquote bool) (string, wordKind) {
	switch x := p.(type) {
	case *syntax.Lit:
		if !unescape {
			return x.Value, kindLiteral
		}
		return unescapeLit(x.Value, inDquote), kindLiteral
	case *syntax.SglQuoted:
		return x.Value, kindLiteral
	case *syntax.DblQuoted:
		// Only literals inside keep the text matchable (e.g. -m "fix && cleanup").
		var text string
		kind := kindLiteral
		for _, ip := range x.Parts {
			t, k := resolvePart(ip, unescape, true)
			text += t
			kind = maxKind(kind, k)
		}
		return text, kind
	case *syntax.ParamExp, *syntax.ArithmExp:
		return "", kindUnresolvable
	case *syntax.CmdSubst, *syntax.ProcSubst:
		return "", kindOpaque
	default:
		// BraceExp, ExtGlob, and anything else: not statically a single literal.
		// Treat as opaque (safe: won't match specific rules, argv[0] fails to resolve).
		return "", kindOpaque
	}
}
