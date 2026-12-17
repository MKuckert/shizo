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
// "Structural denials"): `printf -v NAME`, and `test`/`[` `-v`/`-R`, whose
// array subscripts are arithmetic. A `<subst>` token or an unquoted glob
// (globbed, parallel to argv) may expand to either flag, so it counts too.
func builtinAssigns(argv []string, globbed []bool) bool {
	switch argv[0] {
	case "printf":
		return len(argv) > 1 && (argv[1] == substToken || globbed[1] || strings.HasPrefix(argv[1], "-v"))
	case "test", "[":
		for i, a := range argv[1:] {
			if isVarTestFlag(a) || a == substToken || globbed[i+1] {
				return true
			}
		}
	}
	return false
}

// §2 step 9 — names denied regardless of any allow rule: execution-hiding
// commands, then bash builtins that assign variables, run code, or alter later
// lookup, cwd, or process state. Several have trusted /usr/bin shims on macOS
// (`read`, `hash`, `umask`, …), but bash runs its builtin, not the shim.
var uncondDeny = map[string]bool{
	"eval": true, "exec": true, "source": true, ".": true, "command": true,
	"builtin": true, "enable": true, "trap": true, "xargs": true, "env": true,
	"sudo": true, "doas": true, "su": true, "nohup": true, "setsid": true,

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
// No realpath, no symlink following.
func resolveCommand(name string, trusted []string, cwd, pathEnv string) resolveResult {
	if safeBuiltins[name] {
		return resolveResult{builtin: true}
	}
	if name == "" {
		return resolveResult{err: "empty command name"}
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
