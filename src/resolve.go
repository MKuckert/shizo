package main

import (
	"os"
	"path/filepath"
	"strings"
)

// §3 — the nine safe builtins. These short-circuit to allow without path
// resolution or a rule. Everything else (export, set, shopt, alias, kill,
// history, ...) is denied.
var safeBuiltins = map[string]bool{
	"cd": true, "echo": true, "printf": true, "pwd": true, "true": true,
	"false": true, "test": true, "[": true, ":": true,
}

// builtinAssigns reports whether a safe-builtin argv can assign a shell
// variable a later segment inherits (EVALUATION.md step 8, RULES.md
// "Structural denials"): `printf -v NAME`, a printf format with a `%n`
// conversion (stores the byte count in the next argument's NAME), and
// `test`/`[` `-v`/`-R`, whose array subscripts are arithmetic. A `<subst>`
// token or an unquoted glob (globbed, parallel to argv) may expand to any of
// these, so it counts too.
func builtinAssigns(argv []string, globbed []bool) bool {
	switch argv[0] {
	case "printf":
		if len(argv) < 2 {
			return false
		}
		if argv[1] == substToken || globbed[1] || strings.HasPrefix(argv[1], "-v") {
			return true
		}
		f := 1 // format index; `--` ends options
		if argv[1] == "--" {
			f = 2
		}
		return f < len(argv) && (argv[f] == substToken || globbed[f] || formatAssigns(argv[f]))
	case "test", "[":
		for i, a := range argv[1:] {
			if isVarTestFlag(a) || a == substToken || globbed[i+1] {
				return true
			}
		}
	}
	return false
}

// formatAssigns reports whether a printf format holds a `%n` conversion,
// skipping flags, width, precision, and length modifiers (`%-5ln`). `%%` is a
// literal percent. Over-approximates bash's grammar, the fail-closed side.
func formatAssigns(format string) bool {
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i < len(format) && format[i] == '%' {
			continue
		}
		for i < len(format) && strings.IndexByte("#'-+ 0123456789*.hjlLqtz", format[i]) >= 0 {
			i++
		}
		if i < len(format) && format[i] == 'n' {
			return true
		}
		i-- // rescan the stop byte: `%-%n` must not hide the `%n`
	}
	return false
}

// §2 step 9 — names denied regardless of any allow rule: execution-hiding
// commands, then bash builtins that assign variables, run code, or alter later
// lookup, cwd, or process state. Several have trusted /usr/bin shims on macOS
// (`read`, `hash`, `umask`, …), but bash runs its builtin, not the shim. The
// declaration builtins and `let` parse as their own nodes only when unquoted;
// `'export' PATH=x` is a plain call that still runs the builtin.
var uncondDeny = map[string]bool{
	"eval": true, "exec": true, "source": true, ".": true, "command": true,
	"builtin": true, "enable": true, "trap": true, "xargs": true, "env": true,
	"sudo": true, "doas": true, "su": true, "nohup": true, "setsid": true,

	"export": true, "declare": true, "typeset": true, "readonly": true,
	"local": true, "let": true,
	"read": true, "mapfile": true, "readarray": true, "getopts": true, "wait": true,
	"unset": true, "set": true, "shopt": true, "hash": true, "alias": true,
	"unalias": true, "umask": true, "ulimit": true, "pushd": true, "popd": true,
	"jobs": true, "fc": true, "history": true, "compgen": true, "complete": true,
	"bind": true,
}

type resolveResult struct {
	builtin bool
	path    string // resolved executable path (empty when builtin or on error)
	err     string // non-empty -> deny with this reason
}

// resolveCommand implements §2 step 10: safe-builtin short-circuit, then
// inherited-PATH lookup (slash names relative to cwd), then a trusted-dir check.
// No realpath, no symlink following: spellings whose file only the kernel or the
// shell can tell deny instead.
func resolveCommand(name string, trusted []string, cwd, pathEnv string) resolveResult {
	if safeBuiltins[name] {
		return resolveResult{builtin: true}
	}
	if name == "" {
		return resolveResult{err: "empty command name"}
	}
	if reason := unresolvablePath(name); reason != "" {
		return resolveResult{err: reason + ": " + name}
	}

	if strings.ContainsRune(name, '/') {
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		path = filepath.Clean(path)
		if !isExecutable(path) {
			return resolveResult{err: "command not found: " + name}
		}
		if !dirTrusted(filepath.Dir(path), trusted) {
			return resolveResult{err: "command resolves outside trusted directories: " + path}
		}
		return resolveResult{path: path}
	}

	// Bare name: search the inherited PATH, first match wins (as bash does).
	for _, dir := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		if dir == "" {
			continue // skip empty entries; do not treat as cwd
		}
		cand := filepath.Join(dir, name)
		if isExecutable(cand) {
			if !dirTrusted(filepath.Dir(cand), trusted) {
				return resolveResult{err: "command resolves outside trusted directories: " + cand}
			}
			return resolveResult{path: cand}
		}
	}
	return resolveResult{err: "command not found in PATH: " + name}
}

// unresolvablePath returns why a command name cannot be mapped to a file by its
// text alone, or "". filepath.Clean drops `link/..` where the kernel follows
// link first, and Bash expands a leading `~`. A quoted `~` is literal in Bash
// but denies too, the fail-closed side.
func unresolvablePath(name string) string {
	if strings.HasPrefix(name, "~") {
		return "command path starts with '~', which the shell expands"
	}
	for _, c := range strings.Split(name, "/") {
		if c == ".." {
			return "command path contains '..', which may leave through a symlink"
		}
	}
	return ""
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

func dirTrusted(dir string, trusted []string) bool {
	dir = filepath.Clean(dir)
	for _, t := range trusted {
		if filepath.Clean(t) == dir {
			return true
		}
	}
	return false
}
