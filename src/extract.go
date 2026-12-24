package main

import (
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// mvdan.cc/sh drops NUL bytes, so no literal token can hold one.
const (
	substToken = "\x00subst"
	varToken   = "\x00var"
)

func displayArgv(argv []string) []string {
	out := make([]string, len(argv))
	for i, t := range argv {
		switch t {
		case substToken:
			t = "<subst>"
		case varToken:
			t = "<var>"
		}
		out[i] = t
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
	fed, fedCompound := stdinFedCalls(f)
	syntax.Walk(f, func(n syntax.Node) bool {
		if ex.envMutation == "" {
			ex.envMutation = envMutation(n)
		}
		switch x := n.(type) {
		case *syntax.FuncDecl:
			ex.hasFuncDecl = true
		case *syntax.ParamExp, *syntax.ArithmExp:
			ex.hasExpansion = true
		case *syntax.CmdSubst:
			if x.TempFile || x.ReplyVar {
				ex.funsubs = append(ex.funsubs, x)
			}
		case *syntax.CallExpr:
			cmd := buildCmd(x)
			cmd.stdinFed, cmd.stdinCompound = fed[x], fedCompound[x]
			ex.commands = append(ex.commands, cmd)
		case *syntax.Redirect:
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

// stdinFedCalls finds the commands that a pipe or a redirect feeds, directly or
// as a part of a compound command.
func stdinFedCalls(f *syntax.File) (direct, inCompound map[*syntax.CallExpr]bool) {
	direct, inCompound = map[*syntax.CallExpr]bool{}, map[*syntax.CallExpr]bool{}
	feed := func(cmd syntax.Command) {
		if call, ok := cmd.(*syntax.CallExpr); ok {
			direct[call] = true
		} else if cmd != nil {
			syntax.Walk(cmd, func(n syntax.Node) bool {
				if call, ok := n.(*syntax.CallExpr); ok {
					inCompound[call] = true
				}
				return true
			})
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.BinaryCmd:
			if (x.Op == syntax.Pipe || x.Op == syntax.PipeAll) && x.Y != nil {
				feed(x.Y.Cmd)
			}
		case *syntax.Stmt:
			if slices.ContainsFunc(x.Redirs, isStdinRedirect) {
				feed(x.Cmd)
			}
		}
		return true
	})
	return direct, inCompound
}

// envMutation names the construct if n itself may set a variable. Expansions,
// which may assign too, have their own check.
func envMutation(n syntax.Node) string {
	switch x := n.(type) {
	case *syntax.DeclClause:
		return x.Variant.Value
	case *syntax.LetClause:
		return "let"
	case *syntax.ArithmCmd:
		return "((…))"
	case *syntax.CoprocClause:
		return "coproc"
	case *syntax.ForClause:
		if x.Select {
			return "select"
		}
		return "for"
	case *syntax.BinaryTest:
		// Bash evaluates both operands as arithmetic, which may assign: `[[ X=1 -eq 1 ]]`.
		switch x.Op {
		case syntax.TsEql, syntax.TsNeq, syntax.TsLeq, syntax.TsGeq, syntax.TsLss, syntax.TsGtr:
			return "[[ " + x.Op.String() + " ]]"
		}
	case *syntax.UnaryTest:
		if isVarTestFlag(x.Op.String()) {
			return "[[ " + x.Op.String() + " ]]"
		}
	case *syntax.Stmt:
		if splitVarRedirect(x) {
			return "{varname} redirect"
		}
	case *syntax.Redirect:
		// `{NAME}>file` stores the allocated fd number in NAME.
		if x.N != nil && strings.HasPrefix(x.N.Value, "{") {
			return "{varname} redirect"
		}
	}
	return ""
}

// mvdan.cc/sh recognizes `{arr[0]}>file` only with a literal index and leaves
// `{arr[$(…)]}` as an argument, which Bash still treats as part of the redirect.
func splitVarRedirect(s *syntax.Stmt) bool {
	c, ok := s.Cmd.(*syntax.CallExpr)
	return ok && len(s.Redirs) > 0 && slices.ContainsFunc(c.Args, func(w *syntax.Word) bool {
		shape := unquotedShape(w)
		return strings.HasPrefix(shape, "{") && strings.HasSuffix(shape, "]}")
	})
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

func buildCmd(c *syntax.CallExpr) extractedCmd {
	cmd := extractedCmd{hasAssign: len(c.Assigns) > 0}
	for i, w := range c.Args {
		text, kind := resolveWord(w, i > 0)
		switch kind {
		case kindUnresolvable:
			cmd.unresolvable = true
			text = varToken
		case kindOpaque:
			text = substToken
		}
		cmd.argv = append(cmd.argv, text)
		cmd.globbed = append(cmd.globbed, strings.ContainsAny(unquotedShape(w), "*?["))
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

func resolveWord(w *syntax.Word, unescape bool) (string, wordKind) {
	text, kind := resolveParts(w.Parts, unescape, false)
	if hasBraceExpansion(unquotedShape(w)) {
		kind = kindUnresolvable
	}
	return text, kind
}

func resolveParts(parts []syntax.WordPart, unescape, inDquote bool) (text string, kind wordKind) {
	for _, p := range parts {
		t, k := resolvePart(p, unescape, inDquote)
		text += t
		kind = max(kind, k)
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
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch next := s[i+1]; {
			case next == '\n':
				i++
				continue
			case !inDquote || strings.IndexByte("$`\"\\", next) >= 0:
				i++
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func resolvePart(p syntax.WordPart, unescape, inDquote bool) (string, wordKind) {
	switch x := p.(type) {
	case *syntax.Lit:
		if unescape {
			return unescapeLit(x.Value, inDquote), kindLiteral
		}
		return x.Value, kindLiteral
	case *syntax.SglQuoted:
		// Bash runs $'\x2dv' as -v.
		if !x.Dollar || !strings.ContainsRune(x.Value, '\\') {
			return x.Value, kindLiteral
		}
	case *syntax.DblQuoted:
		// $"…" is locale-translated at runtime.
		if !x.Dollar {
			return resolveParts(x.Parts, unescape, true)
		}
	case *syntax.ParamExp, *syntax.ArithmExp:
	default:
		return "", kindOpaque
	}
	return "", kindUnresolvable
}
