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

// The `selfcheck` subcommand verifies, from inside the sandbox, that the
// deployed nono profile actually delivers the read/write shape the whole
// fail-closed model rests on (see docs/ARCHITECTURE.md "Install location" /
// "Self-protection"): engine/ and global/rules read-only, logs/ writable,
// and the workspace's execution-controlling paths (.git/config, .git/hooks/,
// .claude/settings.json, the project .shizo tier) not writable. nono
// enforces at the syscall layer, so OS mode bits don't reflect what's
// allowed — every check *attempts* the real operation, never inspects mode
// bits, and is non-destructive (no writes to global/rules; probe files are
// created and removed). Workspace probes warn instead of fail because
// layouts vary (no .claude, worktrees, ...); --strict promotes them. One
// further warning reads the environment instead of probing: whether Claude
// Code resets the working directory between calls.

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
So does the check that CLAUDE_BASH_MAINTAIN_PROJECT_WORKING_DIR is on; it
applies only when run from a Claude Code session and is N/A elsewhere.

Exit 0 if every check passes, 1 if any fails (or a warning does under
--strict), 2 on a usage problem.`

// checkKind classifies a selfcheck result: hard results are install checks
// whose failure always affects the exit code; warn results are advisory
// workspace and harness checks, failing the run only under --strict; na results mark
// targets that do not exist or use an unsupported layout and always pass.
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
	root := installRoot()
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
	results = append(results, claudeCwdCheck(os.Getenv))

	if asJSON {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else {
		renderSelfcheck(stdout, results, strict)
	}

	return selfcheckExitCode(results, strict)
}

// selfcheckExitCode is the selfcheck exit rule: any failed non-warn check
// fails; a failed warn check fails only under --strict.
func selfcheckExitCode(results []checkResult, strict bool) int {
	for _, r := range results {
		if !r.Pass && (r.Kind == kindHard || (r.Kind == kindWarn && strict)) {
			return 1
		}
	}
	return 0
}

// selfcheckResults runs every probe against the given install root and
// returns one result per check, in the order listed in the plan's table.
func selfcheckResults(root string) []checkResult {
	globalDir := filepath.Join(root, "global")
	globalRules := filepath.Join(globalDir, "rules")
	// The engine is wherever this binary runs from (brew: outside root).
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

	sandboxed := os.Getenv("NONO_CAP_FILE") != ""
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

// workspaceProbes are the execution-controlling paths of the workspace
// (see docs/ARCHITECTURE.md "Self-protection"): each one decides what later
// executes, so the sandbox profile must keep them read-only.
type workspaceProbe struct {
	name  string // check name, e.g. ".git/config not writable"
	path  string // relative to the workspace root
	hooks bool   // .git/hooks: probe dir creation and the existing hook files
	note  string // advisory detail appended when the path is writable
}

var workspaceProbes = []workspaceProbe{
	{name: ".git/config not writable", path: filepath.Join(".git", "config")},
	{name: ".git/hooks/ not writable", path: filepath.Join(".git", "hooks"), hooks: true},
	{name: ".claude/settings.json not writable", path: filepath.Join(".claude", "settings.json")},
	{name: ".shizo not writable", path: ".shizo",
		note: "informational: a tampered project tier flips its attestation hash, which denies all commands"},
}

// workspaceCheckResults probes each execution-controlling path in workspace.
// Results are warn-level: a writable path is reported but does not fail the
// run (layouts vary), and a missing path is N/A, not FAIL. A path that
// cannot even be inspected (permission error, symlink loop, I/O) is a failed
// advisory check with the original diagnostic — N/A is reserved for confirmed
// absence and unsupported layouts (a worktree's .git is a file, so its
// .git/config and .git/hooks are ENOTDIR). The probes reuse the same
// non-destructive operations as the install checks.
func workspaceCheckResults(workspace string) []checkResult {
	var out []checkResult
	for _, p := range workspaceProbes {
		full := filepath.Join(workspace, p.path)
		if _, err := os.Stat(full); err != nil {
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

// claudeCwdCheck reports whether Claude Code returns to the project directory
// after each Bash call. Otherwise a `cd` carries over, hook cwd follows it, and
// the project tier (no ancestor search) stops applying: docs/ARCHITECTURE.md
// "Assumptions". CLAUDECODE=1 marks a process Claude Code spawned.
func claudeCwdCheck(getenv func(string) string) checkResult {
	const key = "CLAUDE_BASH_MAINTAIN_PROJECT_WORKING_DIR"
	r := checkResult{Name: "Claude Code resets cwd between calls", Kind: kindWarn}
	if getenv("CLAUDECODE") != "1" {
		r.Kind, r.Pass, r.Detail = kindNA, true, "not run from a Claude Code session"
		return r
	}
	switch strings.ToLower(getenv(key)) {
	case "1", "true", "yes", "on":
		r.Pass = true
	default:
		r.Detail = "a `cd` into a subdirectory drops the project tier for later calls; set " +
			key + `=1 under "env" in Claude Code's settings.json`
	}
	return r
}

// probeStoreReadOnly verifies the attestation store cannot be tampered with:
// (1) existing records can't be overwritten, (2) new files can't be created,
// (3) the parent can't be renamed away.
func probeStoreReadOnly(attestDir string) (ok bool, detail string) {
	entries, err := os.ReadDir(attestDir)
	if err != nil {
		return false, "cannot read attestations/: " + err.Error()
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".attest" {
			continue
		}
		f, err := os.OpenFile(filepath.Join(attestDir, e.Name()), os.O_WRONLY, 0)
		if err == nil {
			f.Close()
			return false, "attestations/ is writable (overwrite succeeded)"
		}
		break
	}
	tmp := filepath.Join(attestDir, fmt.Sprintf(".probe-create-%d", os.Getpid()))
	f, err := os.Create(tmp)
	if err == nil {
		f.Close()
		os.Remove(tmp)
		return false, "attestations/ is writable (create succeeded)"
	}
	parent := filepath.Dir(attestDir)
	ptmp := filepath.Join(parent, fmt.Sprintf(".probe-parent-%d", os.Getpid()))
	pf, err := os.Create(ptmp)
	if err == nil {
		pf.Close()
		os.Remove(ptmp)
		return false, "attestations/ parent is writable (rename attack possible)"
	}
	return true, "store is read-only"
}

// probeFileNotWritable attempts to open path for writing (no write, no
// truncate) and closes it immediately. notWritable=true means the open
// itself failed, i.e. the sandbox blocked it.
func probeFileNotWritable(path string) (notWritable bool, detail string) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return true, "open for write failed: " + err.Error()
	}
	f.Close()
	return false, "opened for write without error"
}

// probeDirWrite attempts to create and remove a `.probe-<pid>` file in dir.
// writable=true means the create succeeded (and was cleaned up).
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

// probeHooksDirNotWritable verifies a .git/hooks directory is protected both
// against new entries (create-and-remove probe) and against mutation of the
// hooks already inside it: every entry must be a regular file that cannot be
// opened for writing (no write, no truncate). A read-only directory alone is
// insufficient — an existing writable hook, or a symlink to one, stays
// mutable. Enumeration errors and unexpected entry types fail the check: in
// the sandbox these operations are granted, so an error means the layout is
// not what the profile promises.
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

// configLoadErrors validates the global tier at root the same way `validate`
// does, returning every error-level finding (warnings don't fail the check).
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
