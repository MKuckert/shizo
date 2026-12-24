package main

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// mvdan.cc/sh drops NUL bytes, so no literal token can hold one.
const (
	substToken = "\x00subst"
	varToken   = "\x00var"
)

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

type extractedCmd struct {
	argv          []string
	globbed       []bool
	unresolvable  bool
	hasAssign     bool
	stdinFed      bool
	stdinCompound bool
}

type writeRedirect struct {
	target       string
	unverifiable bool
}

type extraction struct {
	commands     []extractedCmd
	writes       []writeRedirect
	hasFuncDecl  bool
	hasHeredoc   bool
	funsubs      []*syntax.CmdSubst
	envMutation  string
	hasExpansion bool
}

func extract(f *syntax.File) extraction {
	var ex extraction
	stdinSet := map[*syntax.CallExpr]bool{}
	compoundSink := map[*syntax.CallExpr]bool{}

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

	mutation := func(label string) {
		if ex.envMutation == "" {
			ex.envMutation = label
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			ex.hasFuncDecl = true
		case *syntax.DeclClause:
			mutation(x.Variant.Value)
		case *syntax.LetClause:
			mutation("let")
		case *syntax.ArithmCmd:
			mutation("((…))")
		case *syntax.CoprocClause:
			mutation("coproc")
		case *syntax.ForClause:
			if x.Select {
				mutation("select")
			} else {
				mutation("for")
			}
		case *syntax.BinaryTest:
			if isArithmTestOp(x.Op) {
				mutation("[[ " + x.Op.String() + " ]]")
			}
		case *syntax.UnaryTest:
			if isVarTestFlag(x.Op.String()) {
				mutation("[[ " + x.Op.String() + " ]]")
			}
		case *syntax.ParamExp, *syntax.ArithmExp:
			ex.hasExpansion = true
		case *syntax.CmdSubst:
			if x.TempFile || x.ReplyVar {
				ex.funsubs = append(ex.funsubs, x)
			}
		case *syntax.Stmt:
			if splitVarRedirect(x) {
				mutation("{varname} redirect")
			}
		case *syntax.CallExpr:
			ex.commands = append(ex.commands, buildCmd(x, stdinSet, compoundSink))
		case *syntax.Redirect:
			if x.N != nil && strings.HasPrefix(x.N.Value, "{") {
				// `{NAME}>file` stores the allocated fd number in NAME.
				mutation("{varname} redirect")
			}
			if x.Op == syntax.Hdoc || x.Op == syntax.DashHdoc {
				ex.hasHeredoc = true
			}
			if w, ok := classifyRedirect(x); ok {
				ex.writes = append(ex.writes, w)
			}
		}
		return true
	})
	return ex
}

// mvdan.cc/sh recognizes `{arr[0]}>file` only with a literal index and leaves
// `{arr[$(…)]}` as an argument, which Bash still treats as part of the redirect.
func splitVarRedirect(s *syntax.Stmt) bool {
	c, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(s.Redirs) == 0 {
		return false
	}
	for _, w := range c.Args {
		shape := unquotedShape(w)
		if strings.HasPrefix(shape, "{") && strings.HasSuffix(shape, "]}") {
			return true
		}
	}
	return false
}

// Before Bash 5.3, `${ cmd; }` is a bad substitution that ends at the first
// unquoted `}`, so `${ cmd # } | evil` runs evil.
func plainFunsub(command string, x *syntax.CmdSubst) bool {
	start, end := x.Left.Offset(), x.Right.Offset()
	if !x.Right.IsValid() || start > end || end > uint(len(command)) {
		return false
	}
	src := command[start:end]
	return !strings.ContainsAny(src, "}#'\"`\\\r\n") && !strings.Contains(src, "<<")
}

// Bash evaluates an array subscript in `-v NAME` as arithmetic, which may assign.
func isVarTestFlag(op string) bool { return op == "-v" || op == "-R" }

// Bash evaluates both operands as arithmetic, which may assign: `[[ X=1 -eq 1 ]]`.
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
		text, kind := resolveWord(w, i > 0)
		cmd.globbed = append(cmd.globbed, strings.ContainsAny(unquotedShape(w), "*?["))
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

func isStdinRedirect(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.RdrInOut:
		return r.N == nil || r.N.Value == "0"
	}
	return false
}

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
	syntax.Walk(cmd, func(n syntax.Node) bool {
		if ce, ok := n.(*syntax.CallExpr); ok {
			compoundSink[ce] = true
		}
		return true
	})
}

func classifyRedirect(r *syntax.Redirect) (writeRedirect, bool) {
	text, kind := resolveWord(r.Word, true)
	dupFile := r.Op == syntax.DplOut && (kind != kindLiteral || !isFdTarget(text))
	if !isWriteOp(r.Op) && !dupFile {
		return writeRedirect{}, false
	}
	if kind != kindLiteral {
		return writeRedirect{unverifiable: true}, true
	}
	// Bash writes `~/x` to $HOME, and `.?/x` may match `../x`.
	if shape := unquotedShape(r.Word); strings.HasPrefix(shape, "~") || strings.ContainsAny(shape, "*?[") {
		return writeRedirect{unverifiable: true}, true
	}
	return writeRedirect{target: text}, true
}

// Bash takes `1`, `1-`, and `-` after `>&` as a descriptor and any other target
// as a file.
func isFdTarget(target string) bool {
	return target != "" && strings.Trim(strings.TrimSuffix(target, "-"), "0123456789") == ""
}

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
	kindLiteral wordKind = iota
	kindOpaque
	kindUnresolvable
)

func maxKind(a, b wordKind) wordKind {
	if b > a {
		return b
	}
	return a
}

func resolveWord(w *syntax.Word, unescape bool) (string, wordKind) {
	var text string
	kind := kindLiteral
	for _, p := range w.Parts {
		t, k := resolvePart(p, unescape, false)
		text += t
		kind = maxKind(kind, k)
	}
	if hasBraceExpansion(unquotedShape(w)) {
		kind = kindUnresolvable
	}
	return text, kind
}

func unquotedShape(w *syntax.Word) string {
	var b strings.Builder
	for _, p := range w.Parts {
		lit, ok := p.(*syntax.Lit)
		if !ok {
			b.WriteByte('_')
			continue
		}
		for i := 0; i < len(lit.Value); i++ {
			if lit.Value[i] == '\\' {
				b.WriteByte('_')
				i++
				continue
			}
			b.WriteByte(lit.Value[i])
		}
	}
	return b.String()
}

// Bash runs `{--hard,}` as `--hard` but leaves `{}` and `@{1}` literal.
func hasBraceExpansion(shape string) bool {
	var open []int
	lastSep := -1
	for i := 0; i < len(shape); i++ {
		switch shape[i] {
		case '{':
			open = append(open, i)
		case ',':
			lastSep = i
		case '.':
			if i > 0 && shape[i-1] == '.' {
				lastSep = i - 1
			}
		case '}':
			if len(open) == 0 {
				continue
			}
			start := open[len(open)-1]
			open = open[:len(open)-1]
			if lastSep > start {
				return true
			}
		}
	}
	return false
}

// Unquoted, a backslash preserves the next character; inside double quotes it is
// special only before $ ` " \ and newline. Backslash-newline disappears in both.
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
		if next == '\n' {
			i++
			continue
		}
		if inDquote && !strings.ContainsRune("$`\"\\", rune(next)) {
			b.WriteByte(s[i])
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
		if x.Dollar && strings.ContainsRune(x.Value, '\\') {
			// Bash runs $'\x2dv' as -v.
			return "", kindUnresolvable
		}
		return x.Value, kindLiteral
	case *syntax.DblQuoted:
		if x.Dollar {
			// $"…" is locale-translated at runtime.
			return "", kindUnresolvable
		}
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
		return "", kindOpaque
	}
}
