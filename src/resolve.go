package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var safeBuiltins = map[string]bool{
	"cd": true, "echo": true, "printf": true, "pwd": true, "true": true,
	"false": true, "test": true, "[": true, ":": true,
}

// Bash assigns NAME in `printf -v NAME` and for a printf `%n` conversion, and
// evaluates an array subscript in `test -v NAME` as arithmetic. An unquoted glob
// may match a file named `-v`.
func builtinAssigns(argv []string, globbed []bool) bool {
	switch argv[0] {
	case "printf":
		if len(argv) < 2 {
			return false
		}
		if argv[1] == substToken || globbed[1] || strings.HasPrefix(argv[1], "-v") {
			return true
		}
		formatAt := 1
		if argv[1] == "--" {
			formatAt = 2
		}
		return formatAt < len(argv) && (argv[formatAt] == substToken || globbed[formatAt] || formatAssigns(argv[formatAt]))
	case "test", "[":
		for i, a := range argv[1:] {
			if isVarTestFlag(a) || a == substToken || globbed[i+1] {
				return true
			}
		}
	}
	return false
}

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
		i--
	}
	return false
}

// Bash runs its builtin even where a /usr/bin shim exists (`read`, `hash`, …), and
// `'export' PATH=x` parses as a plain call that still runs the builtin.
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
	path    string
	err     string
}

// A nil probe skips the check for changeable PATH entries.
func resolveCommand(name string, trusted []string, cwd, pathEnv string, probe pathProbe) resolveResult {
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

	entries := strings.Split(pathEnv, string(os.PathListSeparator))
	for i, dir := range entries {
		if reason := pathEntryDenyReason(i+1, dir, name); reason != "" {
			return resolveResult{err: reason}
		}
		cand := filepath.Join(dir, name)
		if isExecutable(cand) {
			if !dirTrusted(filepath.Dir(cand), trusted) {
				return resolveResult{err: "command resolves outside trusted directories: " + cand}
			}
			if reason := changeableEntryDenyReason(entries[:i], trusted, name, probe); reason != "" {
				return resolveResult{err: reason}
			}
			return resolveResult{path: cand}
		}
	}
	return resolveResult{err: "command not found in PATH: " + name}
}

// filepath.Clean drops `link/..` where the kernel follows link first, and Bash
// expands a leading `~`.
func unresolvablePath(name string) string {
	if strings.HasPrefix(name, "~") {
		return "command path starts with '~', which the shell expands"
	}
	if hasDotDot(name) {
		return "command path contains '..', which may leave through a symlink"
	}
	return ""
}

// Bash looks up an empty or relative PATH entry from its current directory, which
// `cd` moves, and expands a leading `~` (docs/EVALUATION.md step 10).
func pathEntryDenyReason(pos int, dir, name string) string {
	problem, fix := "", ""
	switch {
	case !filepath.IsAbs(dir):
		problem = "is not an absolute directory"
	case hasDotDot(dir):
		problem, fix = "contains '..'", " without '..'"
	default:
		return ""
	}
	return fmt.Sprintf("PATH entry %d (%q) %s, so bash may run a different file than the one checked: %s; "+
		"use only absolute directories%s in the PATH the harness starts with", pos, dir, problem, name, fix)
}

// shizo resolves every command before Bash runs the first one, so a call could plant
// a program in an earlier entry after the check (docs/EVALUATION.md step 10).
func changeableEntryDenyReason(earlier, trusted []string, name string, probe pathProbe) string {
	if probe == nil {
		return ""
	}
	for i, dir := range earlier {
		if dirTrusted(dir, trusted) {
			continue
		}
		if change := probe(dir); change != "" {
			return fmt.Sprintf("PATH entry %d (%q) can be changed inside the sandbox (%s), so a planted program could run instead of the one checked: %s; "+
				"move the entry behind the trusted directories in the PATH the harness starts with, or make it read-only in the sandbox profile", i+1, dir, change, name)
		}
	}
	return ""
}

func hasDotDot(path string) bool {
	return slices.Contains(strings.Split(path, "/"), "..")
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
