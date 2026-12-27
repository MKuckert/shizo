package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var safeBuiltins = wordSet("cd echo printf pwd true false test [ :")

func IsSafeBuiltin(name string) bool { return safeBuiltins[name] }

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// Bash assigns NAME in `printf -v NAME` and for a printf `%n` conversion, and
// evaluates an array subscript in `test -v NAME` as arithmetic. An unquoted glob
// may match a file named `-v`.
func builtinAssigns(argv []string, globbed []bool) bool {
	unknown := func(i int) bool { return argv[i] == substToken || globbed[i] }
	args := argv[1:]
	switch argv[0] {
	case "printf":
		if len(args) > 0 && (unknown(1) || strings.HasPrefix(args[0], "-v")) {
			return true
		}
		formatAt := 1
		if len(args) > 0 && args[0] == "--" {
			formatAt = 2
		}
		return formatAt < len(argv) && (unknown(formatAt) || formatAssigns(argv[formatAt]))
	case "test", "[":
		for i, a := range args {
			if isVarTestFlag(a) || unknown(i+1) {
				return true
			}
		}
	}
	return false
}

func formatAssigns(format string) bool {
	for {
		_, spec, found := strings.Cut(format, "%")
		if !found {
			return false
		}
		if rest, escaped := strings.CutPrefix(spec, "%"); escaped {
			format = rest
			continue
		}
		format = strings.TrimLeft(spec, "#'-+ 0123456789*.hjlLqtz")
		if strings.HasPrefix(format, "n") {
			return true
		}
	}
}

// Bash runs its builtin even where a /usr/bin shim exists (`read`, `hash`, …), and
// `'export' PATH=x` parses as a plain call that still runs the builtin.
var uncondDeny = wordSet(`
	eval exec source . command builtin enable trap xargs env sudo doas su nohup setsid
	export declare typeset readonly local let
	read mapfile readarray getopts wait unset set shopt hash alias unalias umask ulimit
	pushd popd jobs fc history compgen complete bind`)

func IsUncondDenied(name string) bool { return uncondDeny[filepath.Base(name)] }

type resolveResult struct {
	builtin bool
	path    string
	err     string
}

func resolveCommand(name string, trusted []string, cwd, pathEnv string, probe pathProbe) resolveResult {
	if IsSafeBuiltin(name) {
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
		return resolveFile(filepath.Clean(path), name, trusted)
	}

	entries := strings.Split(pathEnv, string(os.PathListSeparator))
	for i, dir := range entries {
		if reason := pathEntryDenyReason(i+1, dir, name); reason != "" {
			return resolveResult{err: reason}
		}
		path := filepath.Join(dir, name)
		if !isExecutable(path) {
			continue
		}
		res := resolveFile(path, name, trusted)
		if res.err == "" {
			res.err = changeableEntryDenyReason(entries[:i], trusted, name, probe)
		}
		return res
	}
	return resolveResult{err: "command not found in PATH: " + name}
}

func resolveFile(path, name string, trusted []string) resolveResult {
	if !isExecutable(path) {
		return resolveResult{err: "command not found: " + name}
	}
	if !dirTrusted(filepath.Dir(path), trusted) {
		return resolveResult{err: "command resolves outside trusted directories: " + path}
	}
	return resolveResult{path: path}
}

// filepath.Clean drops `link/..` where the kernel follows link first, and Bash
// expands a leading `~`.
func unresolvablePath(name string) string {
	switch {
	case strings.HasPrefix(name, "~"):
		return "command path starts with '~', which the shell expands"
	case hasDotDot(name):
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

// Bash looks the name up again after the check (docs/EVALUATION.md step 10).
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
	return slices.ContainsFunc(trusted, func(t string) bool { return filepath.Clean(t) == filepath.Clean(dir) })
}
