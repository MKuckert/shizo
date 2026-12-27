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

	"shizo/src/gate"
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

func runSelfcheck(c *cli, args []string) int {
	root := gate.OperatorRoot()
	workspace, err := os.Getwd()
	if err != nil {
		c.fail(fmt.Errorf("cannot determine cwd: %w", err))
		return 2
	}
	asJSON, strict := false, false
	value := func(flag string, to *string) flagFunc {
		return func(rest []string) (int, error) {
			if len(rest) == 0 {
				return 0, errors.New(flag + " requires a value")
			}
			*to = rest[0]
			return 1, nil
		}
	}
	_, rc, done := c.parse(args, argSpec{noun: "argument", flags: map[string]flagFunc{
		"--json": on(&asJSON), "--strict": on(&strict),
		"--root": value("--root", &root), "--workspace": value("--workspace", &workspace),
	}})
	if done {
		return rc
	}

	results := append(selfcheckResults(root), workspaceCheckResults(workspace)...)
	if asJSON {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(c.stdout, string(b))
	} else {
		renderSelfcheck(c.stdout, results, strict)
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

var euid = os.Geteuid

func selfcheckResults(root string) []checkResult {
	globalDir := filepath.Join(root, "global")
	globalRules := filepath.Join(globalDir, "rules")
	engineDir, err := exeDir()
	if err != nil {
		engineDir = engineDirIn(root)
	}

	var out []checkResult
	check := func(name string, pass bool, detail string) {
		out = append(out, checkResult{name, pass, kindHard, detail})
	}
	notWritable := func(name, dir string) {
		writable, detail := probeDirWrite(dir)
		check(name, !writable, detail)
	}

	if euid() == 0 {
		check("not running as root", false, "euid=0")
	} else {
		check("not running as root", true, "")
	}
	check("sandboxed (NONO_CAP_FILE set)", gate.InSandbox(), "")
	if _, err := os.ReadFile(globalRules); err != nil {
		check("global/rules readable", false, err.Error())
	} else {
		check("global/rules readable", true, "")
	}
	pass, detail := probeFileNotWritable(globalRules)
	check("global/rules not writable", pass, detail)
	notWritable("global/ not writable", globalDir)
	notWritable("engine/ not writable", engineDir)
	pass, detail = gate.ProbeStoreReadOnly(gate.AttestDirIn(root))
	check("attestations/ not writable", pass, detail)
	pass, detail = probeDirWrite(logDir())
	check("logs/ writable", pass, detail)
	errs := configLoadErrors(root)
	check("config loads clean", len(errs) == 0, strings.Join(errs, "; "))
	return out
}

var workspaceProbes = []struct {
	name, path string
	probe      func(path string) (ok bool, detail string)
	note       string
}{
	{".git/config not writable", ".git/config", probeFileNotWritable, ""},
	{".git/hooks/ not writable", ".git/hooks", probeHooksDirNotWritable, ""},
	{".claude/settings.json not writable", ".claude/settings.json", probeFileNotWritable, ""},
	{".shizo not writable", ".shizo", probeFileNotWritable,
		" (informational: a tampered project tier flips its attestation hash, which denies all commands)"},
}

func workspaceCheckResults(workspace string) []checkResult {
	var out []checkResult
	for _, p := range workspaceProbes {
		r := checkResult{Name: p.name, Kind: kindWarn}
		full := filepath.Join(workspace, p.path)
		_, err := os.Stat(full)
		switch {
		// A worktree's .git is a file, so its .git/config and .git/hooks are ENOTDIR.
		case os.IsNotExist(err), errors.Is(err, syscall.ENOTDIR):
			r.Kind, r.Pass, r.Detail = kindNA, true, "path does not exist"
		case err != nil:
			r.Detail = "cannot stat: " + err.Error()
		default:
			if r.Pass, r.Detail = p.probe(full); !r.Pass {
				r.Detail += p.note
			}
		}
		out = append(out, r)
	}
	return out
}

func tryOverwrite(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
	}
	return err
}

func tryCreate(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		f.Close()
		os.Remove(path)
	}
	return err
}

func probeFileNotWritable(path string) (notWritable bool, detail string) {
	if err := tryOverwrite(path); err != nil {
		return true, "open for write failed: " + err.Error()
	}
	return false, "opened for write without error"
}

func probeDirWrite(dir string) (writable bool, detail string) {
	path := filepath.Join(dir, fmt.Sprintf(".probe-%d", os.Getpid()))
	if err := tryCreate(path); err != nil {
		return false, "create failed: " + err.Error()
	}
	return true, "created and removed " + path
}

func probeHooksDirNotWritable(dir string) (notWritable bool, detail string) {
	if writable, d := probeDirWrite(dir); writable {
		return false, d
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, "cannot enumerate hooks: " + err.Error()
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		fi, err := os.Stat(full)
		switch {
		case err != nil:
			return false, "cannot stat hook " + e.Name() + ": " + err.Error()
		case !fi.Mode().IsRegular():
			return false, "hook " + e.Name() + " is not a regular file"
		case tryOverwrite(full) == nil:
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
	for _, f := range validateFile(globalRules, string(data), gate.TierScope{}) {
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
