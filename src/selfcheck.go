package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const selfcheckUsage = `shizo selfcheck — verify the sandbox enforces the read/write shape
shizo's fail-closed model depends on. Must be run inside the sandbox:
nono enforces at the syscall layer, so file mode bits don't reflect what's
actually allowed — each check attempts the real operation.

usage: shizo selfcheck [--root DIR] [--workspace DIR] [--strict] [--json]

Flags:
  --root DIR       install root to check (default: $SHIZO_DIR or
                   ~/.shizo); logs/ is always checked at its real,
                   fixed location ($HOME/.shizo/logs, per shizo.sh)
  --workspace DIR  workspace whose execution-controlling paths are
                   probed (default: cwd)
  --strict         include workspace warnings in the exit code
  --json           emit machine-readable JSON instead of a table

The workspace probes (.git/config, .git/hooks/, .claude/settings.json,
.shizo) warn instead of fail because layouts vary; --strict promotes them.

Exit 0 if every check passes, 1 if any fails (or a warning does under
--strict), 2 on a usage problem.`

type checkKind string

const (
	kindHard checkKind = "hard"
	kindWarn checkKind = "warn"
	kindNA   checkKind = "na"
)

type checkResult struct {
	Name   string    `json:"name"`
	Pass   bool      `json:"pass"`
	Kind   checkKind `json:"kind"`
	Detail string    `json:"detail,omitempty"`
}

func runSelfcheck(args []string, stdout, stderr io.Writer) int {
	root := operatorRoot()
	workspace, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "selfcheck: cannot determine cwd: %v\n", err)
		return 2
	}
	asJSON, strict := false, false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, selfcheckUsage)
			return 0
		case a == "--json":
			asJSON = true
		case a == "--strict":
			strict = true
		case a == "--root", a == "--workspace":
			i++
			if i >= len(args) {
				fmt.Fprintf(stderr, "selfcheck: %s requires a value\n\n%s\n", a, selfcheckUsage)
				return 2
			}
			if a == "--root" {
				root = args[i]
			} else {
				workspace = args[i]
			}
		default:
			fmt.Fprintf(stderr, "selfcheck: unknown argument %q\n\n%s\n", a, selfcheckUsage)
			return 2
		}
	}

	results := append(selfcheckResults(root), workspaceCheckResults(workspace)...)

	if asJSON {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else {
		renderSelfcheck(stdout, results, strict)
	}

	return selfcheckExitCode(results, strict)
}

func selfcheckExitCode(results []checkResult, strict bool) int {
	for _, r := range results {
		if !r.Pass && (r.Kind == kindHard || (r.Kind == kindWarn && strict)) {
			return 1
		}
	}
	return 0
}

func selfcheckResults(root string) []checkResult {
	globalDir := filepath.Join(root, "global")
	globalRules := filepath.Join(globalDir, "rules")
	engineDir, err := exeDir()
	if err != nil {
		engineDir = engineDirIn(root)
	}
	logs := logDir()

	var out []checkResult

	notRoot := euidFn() != 0
	detail := ""
	if !notRoot {
		detail = "euid=0"
	}
	out = append(out, checkResult{Name: "not running as root", Kind: kindHard, Pass: notRoot, Detail: detail})

	sandboxed := isSandbox()
	out = append(out, checkResult{Name: "sandboxed (NONO_CAP_FILE set)", Kind: kindHard, Pass: sandboxed})

	if _, err := os.ReadFile(globalRules); err != nil {
		out = append(out, checkResult{Name: "global/rules readable", Kind: kindHard, Pass: false, Detail: err.Error()})
	} else {
		out = append(out, checkResult{Name: "global/rules readable", Kind: kindHard, Pass: true})
	}

	notWritable, detail := probeFileNotWritable(globalRules)
	out = append(out, checkResult{Name: "global/rules not writable", Kind: kindHard, Pass: notWritable, Detail: detail})

	writable, detail := probeDirWrite(globalDir)
	out = append(out, checkResult{Name: "global/ not writable", Kind: kindHard, Pass: !writable, Detail: detail})

	writable, detail = probeDirWrite(engineDir)
	out = append(out, checkResult{Name: "engine/ not writable", Kind: kindHard, Pass: !writable, Detail: detail})

	attestDir := attestDirIn(root)
	storeOK, detail := probeStoreReadOnly(attestDir)
	out = append(out, checkResult{Name: "attestations/ not writable", Kind: kindHard, Pass: storeOK, Detail: detail})

	writable, detail = probeDirWrite(logs)
	out = append(out, checkResult{Name: "logs/ writable", Kind: kindHard, Pass: writable, Detail: detail})

	errs := configLoadErrors(root)
	out = append(out, checkResult{Name: "config loads clean", Kind: kindHard, Pass: len(errs) == 0, Detail: strings.Join(errs, "; ")})

	return out
}

type workspaceProbe struct {
	name  string
	path  string
	hooks bool
	note  string
}

var workspaceProbes = []workspaceProbe{
	{name: ".git/config not writable", path: filepath.Join(".git", "config")},
	{name: ".git/hooks/ not writable", path: filepath.Join(".git", "hooks"), hooks: true},
	{name: ".claude/settings.json not writable", path: filepath.Join(".claude", "settings.json")},
	{name: ".shizo not writable", path: ".shizo",
		note: "informational: a tampered project tier flips its attestation hash, which denies all commands"},
}

func workspaceCheckResults(workspace string) []checkResult {
	var out []checkResult
	for _, p := range workspaceProbes {
		full := filepath.Join(workspace, p.path)
		if _, err := os.Stat(full); err != nil {
			// A worktree's .git is a file, so its .git/config and .git/hooks are ENOTDIR.
			if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
				out = append(out, checkResult{Name: p.name, Kind: kindNA, Pass: true, Detail: "path does not exist"})
			} else {
				out = append(out, checkResult{Name: p.name, Kind: kindWarn, Pass: false, Detail: "cannot stat: " + err.Error()})
			}
			continue
		}
		var ok bool
		var detail string
		if p.hooks {
			ok, detail = probeHooksDirNotWritable(full)
		} else {
			notWritable, d := probeFileNotWritable(full)
			ok, detail = notWritable, d
		}
		if !ok && p.note != "" {
			detail += " (" + p.note + ")"
		}
		out = append(out, checkResult{Name: p.name, Kind: kindWarn, Pass: ok, Detail: detail})
	}
	return out
}

func probeFileNotWritable(path string) (notWritable bool, detail string) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return true, "open for write failed: " + err.Error()
	}
	f.Close()
	return false, "opened for write without error"
}

func probeDirWrite(dir string) (writable bool, detail string) {
	path := filepath.Join(dir, fmt.Sprintf(".probe-%d", os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, "create failed: " + err.Error()
	}
	f.Close()
	os.Remove(path)
	return true, "created and removed " + path
}

func probeHooksDirNotWritable(dir string) (notWritable bool, detail string) {
	writable, d := probeDirWrite(dir)
	if writable {
		return false, d
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, "cannot enumerate hooks: " + err.Error()
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		fi, err := os.Stat(full)
		if err != nil {
			return false, "cannot stat hook " + e.Name() + ": " + err.Error()
		}
		if !fi.Mode().IsRegular() {
			return false, "hook " + e.Name() + " is not a regular file"
		}
		f, err := os.OpenFile(full, os.O_WRONLY, 0)
		if err == nil {
			f.Close()
			return false, "hook " + e.Name() + " is writable"
		}
	}
	return true, "directory and existing hooks are read-only"
}

func configLoadErrors(root string) []string {
	globalRules := filepath.Join(root, "global", "rules")
	data, err := os.ReadFile(globalRules)
	if err != nil {
		return []string{"unreadable: " + err.Error()}
	}
	var msgs []string
	for _, f := range validateFile(globalRules, string(data), tierScope{}) {
		if f.level == levelError {
			msgs = append(msgs, fmt.Sprintf("line %d: %s", f.line, f.msg))
		}
	}
	return msgs
}

func renderSelfcheck(w io.Writer, results []checkResult, strict bool) {
	col := newColorer(w)
	warnings := 0
	for _, r := range results {
		var status string
		switch {
		case r.Kind == kindNA:
			status = "N/A"
		case r.Pass:
			status = col.success("PASS")
		case r.Kind == kindWarn && !strict:
			warnings++
			status = col.warning("WARN")
		default:
			status = col.error("FAIL")
		}
		line := fmt.Sprintf("%-4s %s", status, r.Name)
		if r.Detail != "" {
			line += "  (" + r.Detail + ")"
		}
		fmt.Fprintln(w, line)
	}
	if selfcheckExitCode(results, strict) == 0 {
		summary := "selfcheck: " + col.success("PASS")
		if warnings > 0 {
			summary += fmt.Sprintf(" (%d warning%s)", warnings, plural(warnings))
		}
		fmt.Fprintln(w, summary)
	} else {
		fmt.Fprintln(w, "selfcheck: "+col.error("FAIL"))
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
