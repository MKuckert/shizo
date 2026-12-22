package main

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// boundaryMismatch reports the first construct whose end the parser and Bash
// may place differently, or "" (§2 step 5). Text the parser files as data past
// Bash's end would run unchecked. command is the source f was parsed from,
// with comments kept.
func boundaryMismatch(command string, f *syntax.File) string {
	// The parser joins lines at `\` CR LF; Bash escapes the CR and ends the line.
	if strings.Contains(command, "\\\r\n") {
		return "backslash before a CR LF line ending"
	}
	reason := ""
	var stack []syntax.Node // ancestors of the current node
	substs, bquotes := 0, 0 // how many of them are substitutions, backquoted ones
	count := func(n syntax.Node, d int) {
		switch x := n.(type) {
		case *syntax.CmdSubst:
			substs += d
			if x.Backquotes {
				bquotes += d
			}
		case *syntax.ProcSubst:
			substs += d
		}
	}
	// Nested bodies are reread once per level. Hook input is unbounded and a
	// timed-out hook fails open, so give up instead of going quadratic.
	budget := 16 * len(command)
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			count(stack[len(stack)-1], -1)
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		count(n, 1)
		if reason != "" {
			return true
		}
		switch x := n.(type) {
		case *syntax.Comment:
			// Bash 3.2 counts parentheses and quotes inside the comment.
			if substs > 0 {
				reason = "comment inside a command or process substitution"
			}
		case *syntax.CmdSubst:
			// Bash ends at the first unescaped backquote, even a quoted one.
			if x.Backquotes && strings.Contains(span(command, x.Left.Offset()+1, x.Right.Offset()), "`") {
				reason = "backquote inside a backquoted substitution"
			}
		case *syntax.Redirect:
			if x.Op != syntax.Hdoc && x.Op != syntax.DashHdoc {
				break
			}
			if x.Hdoc != nil {
				budget -= int(x.Hdoc.End().Offset()) - int(x.Hdoc.Pos().Offset())
			}
			if bquotes > 0 {
				reason = "here-document inside backquotes"
			} else if budget < 0 {
				reason = "deeply nested here-document"
			} else if !hdocEndVerified(command, x, substs > 0) {
				reason = "here-document whose end cannot be verified"
			}
		}
		return true
	})
	return reason
}

// span returns command[start:end], or "" when the offsets do not fit.
func span(command string, start, end uint) string {
	if start > end || end > uint(len(command)) {
		return ""
	}
	return command[start:end]
}

// hdocEndVerified rereads the body of r line by line as Bash does and reports
// whether the first line equal to the delimiter is the one the parser closed
// at. Bash ignores quotes and substitutions while looking for that line, and
// joins `\`-newline first unless the delimiter is quoted.
func hdocEndVerified(command string, r *syntax.Redirect, inSubst bool) bool {
	if !r.ClosePos.IsValid() {
		return false
	}
	delim, quoted, ok := hdocDelim(r.Word)
	if !ok {
		return false
	}
	end := int(r.ClosePos.Offset())
	pos := end // an empty body has no Hdoc
	if r.Hdoc != nil {
		pos = int(r.Hdoc.Pos().Offset())
	}
	if pos > end || end > len(command) {
		return false
	}
	// Back up over tabs `<<-` stripped to the start of the first line. A
	// continuation right before it leaves the start of the body unclear.
	for pos > 0 && command[pos-1] == '\t' {
		pos--
	}
	if pos == 0 || command[pos-1] != '\n' || strings.HasSuffix(command[:pos], "\\\n") {
		return false
	}
	for pos <= end {
		line, next := hdocLine(command, pos, !quoted)
		if r.Op == syntax.DashHdoc {
			line = strings.TrimLeft(line, "\t")
		}
		if line == delim {
			return strings.Trim(command[pos:end], "\t") == ""
		}
		// Inside $(…) Bash may close at a line that only starts with the
		// delimiter: `EOF)`, `EOF )`, `EOFx)`, `EOF #)`.
		if inSubst && strings.HasPrefix(line, delim) {
			return false
		}
		if next >= len(command) {
			return false
		}
		pos = next
	}
	return false
}

// hdocLine returns the line at pos without its newline and the offset of the
// next one. With join, an unescaped `\`-newline continues the line.
func hdocLine(command string, pos int, join bool) (string, int) {
	var b strings.Builder
	for i := pos; i < len(command); i++ {
		switch {
		case command[i] == '\n':
			return b.String(), i + 1
		case join && command[i] == '\\' && i+1 < len(command):
			i++
			if command[i] != '\n' {
				b.WriteByte('\\')
				b.WriteByte(command[i])
			}
		default:
			b.WriteByte(command[i])
		}
	}
	return b.String(), len(command)
}

// hdocDelim returns the closing word and whether any of it is quoted. ok is
// false for `$'…'`, `$"…"`, and expansions, which shells read differently.
func hdocDelim(w *syntax.Word) (delim string, quoted, ok bool) {
	delim, kind := resolveWord(w, true)
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			quoted = quoted || strings.Contains(x.Value, "\\")
		case *syntax.SglQuoted:
			quoted = true
			if x.Dollar {
				return "", true, false
			}
		case *syntax.DblQuoted:
			quoted = true
		}
	}
	return delim, quoted, kind == kindLiteral
}
