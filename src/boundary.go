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
	substs := 0             // how many of them are substitutions
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			if isSubst(stack[len(stack)-1]) {
				substs--
			}
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		if isSubst(n) {
			substs++
		}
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
		}
		return true
	})
	return reason
}

func isSubst(n syntax.Node) bool {
	switch n.(type) {
	case *syntax.CmdSubst, *syntax.ProcSubst:
		return true
	}
	return false
}

// span returns command[start:end], or "" when the offsets do not fit.
func span(command string, start, end uint) string {
	if start > end || end > uint(len(command)) {
		return ""
	}
	return command[start:end]
}
