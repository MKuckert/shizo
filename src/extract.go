package main

import (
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
	globbed       []bool   // per argv word: unquoted glob character (may match a `-v` file)
	unresolvable  bool     // §2 step 7: ParamExp/ArithmExp, brace expansion, or $'\…' in argv
	hasAssign     bool     // §2 step 8: assignment prefix or bare assignment
	stdinFed      bool     // stdin redirect (<, <<, <<<, <>) or pipe RHS
	stdinCompound bool     // pipe/redirect feeds a compound (non-CallExpr) sink
}

// writeRedirect is a write-target redirection collected for containment (§2 step 12).
type writeRedirect struct {
	target       string // resolved literal target ("" if unverifiable)
	unverifiable bool   // expansion, substitution, leading `~`, or glob in the target -> deny
}

type extraction struct {
	commands    []extractedCmd
	writes      []writeRedirect
	hasFuncDecl bool // §2 step 5: a FuncDecl anywhere -> deny
	hasHeredoc  bool // §2 step 5: a `<<` or `<<-` anywhere -> deny
	// §2 step 5: every `${ cmd;}`/`${|cmd;}`; inner commands are in commands too
	funsubs []*syntax.CmdSubst
	// §2 step 8: first syntax that assigns a variable later segments inherit
	// (export, let, ((…)), for, coproc, {fd}>, …), by display name -> deny
	envMutation string
	// §2 step 7: a ParamExp/ArithmExp in any word — argv, [[ ]] operand, case
	// subject/pattern, loop word list, redirect target -> deny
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
			// `for`/`select` assign the loop variable; a C-style header is arithmetic.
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
				// `{NAME}>file` stores the allocated fd number in NAME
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

// splitVarRedirect reports whether s may hold a `{arr[$(…)]}>file` redirect.
// The parser recognizes only a literal index and leaves any other as an
// argument. Any such argument next to any redirect counts: comparing positions
// would have to see through line continuations.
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

// plainFunsub reports whether every shell ends the `${ cmd; }` at the same `}`
// (§2 step 5). Before Bash 5.3 the form is a bad substitution that ends at the
// first unquoted `}`, so `${ cmd # } | evil` would run evil. Quotes, escapes,
// comments, heredocs, and newlines all shift where a shell looks for it.
// command is the source f was parsed from.
func plainFunsub(command string, x *syntax.CmdSubst) bool {
	start, end := x.Left.Offset(), x.Right.Offset()
	if !x.Right.IsValid() || start > end || end > uint(len(command)) {
		return false
	}
	src := command[start:end]
	return !strings.ContainsAny(src, "}#'\"`\\\r\n") && !strings.Contains(src, "<<")
}

// isVarTestFlag reports whether a test operator names a variable (`-v NAME`,
// `-R NAME`); bash evaluates an array subscript in NAME as arithmetic, which
// may assign. Shared by `[[ ]]` and the `test`/`[` builtins (§2 step 8).
func isVarTestFlag(op string) bool { return op == "-v" || op == "-R" }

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
	text, kind := resolveWord(r.Word, true)
	dupFile := r.Op == syntax.DplOut && (kind != kindLiteral || !isFdTarget(text))
	if !isWriteOp(r.Op) && !dupFile {
		return writeRedirect{}, false
	}
	if kind != kindLiteral {
		// ParamExp/CmdSubst target: cannot verify containment -> deny.
		return writeRedirect{unverifiable: true}, true
	}
	// Bash writes `~/x` to $HOME, and `.?/x` may match `../x`.
	if shape := unquotedShape(r.Word); strings.HasPrefix(shape, "~") || strings.ContainsAny(shape, "*?[") {
		return writeRedirect{unverifiable: true}, true
	}
	return writeRedirect{target: text}, true
}

// isFdTarget reports whether a `>&` target duplicates, moves, or closes a file
// descriptor (`1`, `1-`, `-`). Bash writes to any other target as a file.
func isFdTarget(target string) bool {
	return target != "" && strings.Trim(strings.TrimSuffix(target, "-"), "0123456789") == ""
}

// isWriteOp reports whether the operator creates/truncates/appends a file target.
// `<&`, heredocs, and reads carry no containable file target; `>&` may, see
// isFdTarget.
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
	kindUnresolvable                 // ParamExp/ArithmExp, brace expansion, $'\…' -> not knowable at parse time
)

func maxKind(a, b wordKind) wordKind {
	if b > a {
		return b
	}
	return a
}

// resolveWord flattens a Word to literal text (§2 step 6), reporting how
// resolvable it is. Unresolvable dominates opaque dominates literal. Brace
// expansion is unresolvable: `{--hard,}` would reach a HAS rule as one
// token but run as `--hard`.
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

// unquotedShape returns w's unquoted, unescaped characters — the ones bash
// may brace- or glob-expand. Quoted parts, substitutions, and backslash-escaped
// characters each collapse to a neutral '_'.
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
				i++ // the escaped byte is literal
				continue
			}
			b.WriteByte(lit.Value[i])
		}
	}
	return b.String()
}

// hasBraceExpansion reports whether shape holds a `{…}` pair enclosing a
// comma or `..` — a list or sequence bash would expand. `{}` and `@{1}` do
// not qualify. Over-approximates bash's grammar, which is the fail-closed side.
// Linear: a pair encloses a separator iff the last one seen starts after its
// `{` — hook input is unbounded, so no per-pair rescan.
func hasBraceExpansion(shape string) bool {
	var open []int
	lastSep := -1 // start of the most recent `,` or `..`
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
		if x.Dollar && strings.ContainsRune(x.Value, '\\') {
			// $'\x2dv' runs as -v; escapes stay undecoded, so deny (§2 step 6)
			return "", kindUnresolvable
		}
		return x.Value, kindLiteral
	case *syntax.DblQuoted:
		if x.Dollar {
			return "", kindUnresolvable // $"…" is locale-translated at runtime
		}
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
