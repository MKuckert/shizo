package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The `edit` subcommand is operator-only, like attest/validate/test/selfcheck:
// it never touches the hook pipeline. It opens a rule tier in $EDITOR and, on
// a clean editor exit, attests the result through attestPath — the same code
// path as `attest`. With --merge it writes the tier itself, from a draft the
// operator confirms. See docs/RULES.md "Attestation".

const editUsage = `shizo edit — change a rule tier and attest it afterwards.

usage: shizo edit [--global]
       shizo edit [--global] --merge FILE

Without --global, opens the project tier <cwd>/.shizo; with --global, the
resolved global tier ($SHIZO_DIR/global/rules). The editor is $EDITOR, falling
back to $VISUAL; if neither is set this exits with an error — shizo never
guesses an editor. A non-zero editor exit (the user cancelled) skips
attestation and exits 0, so the tier stays unattested. A clean editor exit
attests the file directly, unchanged or not.

--merge adds the allow/ask/deny rules in FILE to the tier without an editor. A
rule the tier already has gets FILE's verb and, if given, its reason in place;
others are appended. It never removes a rule, and a FILE with a directive or a
malformed line is rejected. After validating the result it prints what changes
since the last attestation, earlier unattested edits included, and asks before
it writes and attests exactly that. This needs a terminal. Declining writes
nothing and exits 0. A missing project tier is created.

Run this outside the sandbox: the attestation record lands in
$SHIZO_DIR/attestations/, outside the sandbox writable set. Never touches the
hook pipeline.`

func runEdit(args []string, stdout, stderr io.Writer) int {
	global, merge := false, false
	var draftPath string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--global":
			global = true
		case a == "--merge":
			if i++; merge || i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(stderr, "edit: --merge needs one FILE\n\n%s\n", editUsage)
				return 2
			}
			merge, draftPath = true, args[i]
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, editUsage)
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "edit: unknown flag %q\n\n%s\n", a, editUsage)
			return 2
		default:
			fmt.Fprintf(stderr, "edit: too many arguments\n\n%s\n", editUsage)
			return 2
		}
	}

	// The attestation record lands in $SHIZO_DIR/attestations/, outside the
	// sandbox's writable set — bail before opening the editor.
	if os.Getenv("NONO_CAP_FILE") != "" {
		fmt.Fprintln(stderr, "edit: this command must be run outside the sandbox")
		return 1
	}

	path := globalRulesPath()
	if !global {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "edit: %s\n", err)
			return 1
		}
		path = projectRulesPathFor(cwd)
	}

	if merge {
		draft, err := os.ReadFile(draftPath)
		if err != nil {
			fmt.Fprintf(stderr, "edit: draft unreadable: %s\n", escapeHidden(err.Error()))
			return 1
		}
		return mergeIntoTier(path, global, string(draft), stdout, stderr)
	}

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}

	// $EDITOR may carry its own flags (e.g. "vi -e"); split on whitespace
	// and exec directly — no shell, so the path needs no quoting. The
	// editor spec itself is not shell-parsed: a quoted argument in $EDITOR
	// is split on its spaces. Fields also collapses an unset or
	// whitespace-only $EDITOR to nothing.
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		fmt.Fprintln(stderr, "edit: neither $EDITOR nor $VISUAL is set")
		return 1
	}
	cmd := exec.Command(fields[0], append(fields[1:], path)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// The user cancelled: skipping attestation is the safe
			// direction — an unattested tier keeps denying everything.
			fmt.Fprintln(stdout, "editor exited non-zero — attestation skipped")
			return 0
		}
		fmt.Fprintf(stderr, "edit: %s\n", err)
		return 1
	}

	tier, recordPath, err := attestPath(path, global)
	if err != nil {
		fmt.Fprintf(stderr, "edit: %s\n", err)
		return 1
	}
	printAttested(stdout, tier, path, recordPath)
	return 0
}

// confirmTerminal returns the input a confirmation is read from. ok is false
// unless the operator can both see the diff and answer it. Var so tests can
// supply an answer; the binary has no flag or variable that does.
var confirmTerminal = func(stdout io.Writer) (in io.Reader, ok bool) {
	return os.Stdin, isTerminal(os.Stdin) && isTerminal(stdout)
}

// confirm asks on the terminal; anything but a full line saying yes is a no.
func confirm(in io.Reader, stdout io.Writer, question string) bool {
	fmt.Fprintf(stdout, "%s [y/N] ", question)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		fmt.Fprintln(stdout)
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// mergeIntoTier merges a draft's rules into the tier at path, shows the
// operator what that approves, and on a yes writes and attests it (docs/RULES.md
// "Attestation"). The draft is agent-writable and so is a project tier: both are
// passed in or read once, up front, and what is written and attested is what was
// shown.
func mergeIntoTier(path string, global bool, draft string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "edit: %s\n", escapeHidden(err.Error()))
		return 1
	}
	in, ok := confirmTerminal(stdout)
	if !ok {
		return fail(errors.New("no terminal to confirm on: --merge needs stdin and stdout to be one"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fail(err)
	}
	before, err := readTierFile(abs)
	if err != nil {
		return fail(err)
	}
	if global && !before.exists {
		return fail(errors.New("no global tier at " + abs))
	}
	merged, err := mergeRules(string(before.data), draft)
	if err != nil {
		return fail(err)
	}

	sc := operatorScope(abs, global)
	if report(stdout, validateFile(abs+" (merged)", merged, sc)) != 0 {
		return fail(errors.New("the merged tier has errors; nothing written"))
	}
	norm, reason, ok := normalizeTier(merged, sc)
	if !ok {
		return fail(errors.New(reason))
	}
	header, lines, err := changesSinceAttested(abs, global, norm)
	if err != nil {
		return fail(err)
	}
	if len(lines) == 0 && merged == string(before.data) {
		fmt.Fprintln(stdout, "nothing to merge: the tier already has these rules and is attested")
		return 0
	}
	fmt.Fprintf(stdout, "\n%s", header)
	printDiffLines(stdout, newColorer(stdout), lines)
	if len(lines) == 0 {
		fmt.Fprintln(stdout, "(no change: the merge restores the attested rules)")
	}
	if !confirm(in, stdout, "\nWrite and attest this tier?") {
		fmt.Fprintln(stdout, "declined — nothing written")
		return 0
	}

	err = atomicReplace(abs, []byte(merged), before.mode, func() error {
		now, err := readTierFile(abs)
		if err != nil {
			return err
		}
		if now.exists != before.exists || now.mode != before.mode || !bytes.Equal(now.data, before.data) {
			return errors.New("the tier changed on disk in the meantime; nothing written, run the command again")
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	tier, recordPath, err := attestNorm(norm, abs, global)
	if err != nil {
		// The safe direction: the tier does not match its record.
		flag := ""
		if global {
			flag = " --global"
		}
		return fail(fmt.Errorf("the tier is written but not attested (%w); check `shizo attest --diff%s`, then run `shizo attest%s`", err, flag, flag))
	}
	printAttested(stdout, tier, abs, recordPath)
	return 0
}

// tierFile is a tier as found on disk; a missing one is empty.
type tierFile struct {
	exists bool
	mode   fs.FileMode
	data   []byte
}

// readTierFile reads the tier --merge is about to replace. It refuses anything
// but a regular file: a rename would replace a symlink, and following one would
// let a link planted at a project's .shizo choose the file that is written.
func readTierFile(path string) (tierFile, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return tierFile{mode: 0o644}, nil
	}
	if err != nil {
		return tierFile{}, err
	}
	if !fi.Mode().IsRegular() {
		return tierFile{}, errors.New("not a regular file, change it with plain `shizo edit`: " + path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return tierFile{}, err
	}
	return tierFile{exists: true, mode: fi.Mode().Perm(), data: data}, nil
}

// changesSinceAttested returns the diff --merge asks about: the last attested
// rules against norm, plus the trusted-PATH snapshot a global attestation
// approves. A record the diff cannot rely on counts as none, so that everything
// is shown as added.
func changesSinceAttested(abs string, global bool, norm tierNorm) (header string, lines []string, err error) {
	tier, recordPath := "project", projectAttestPath(installRoot(), abs)
	if global {
		tier, recordPath = "global", globalAttestPath(installRoot())
	}
	data, err := os.ReadFile(recordPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	record, attested := parseAttestFields(string(data)), parseAttestRules(string(data))
	from := fmt.Sprintf("attested %s tier (%s by %s)", tier, record["attested-at"], record["attested-by"])
	switch {
	case err != nil:
		record, attested, from = nil, nil, "no attestation record for "+tier+" tier"
	case record["schema"] != attestSchema || record["norm-version"] != normVersion ||
		record["rules-hash"] != hashCanonical(strings.Join(attested, "\n")):
		record, attested, from = nil, nil, "no usable attestation record for "+tier+" tier"
	}
	var current []string
	if norm.canonical != "" {
		current = strings.Split(norm.canonical, "\n")
	}
	lines = pairLines(diffLines(attested, current))
	if global {
		drift := pathDriftLines(norm, record, os.Getenv("PATH"))
		if record == nil && len(drift) > 0 {
			drift = drift[1:] // nothing was attested before
		}
		lines = append(lines, drift...)
	}
	return fmt.Sprintf("--- %s\n+++ merged %s tier %s\n", escapeHidden(from), tier, escapeHidden(abs)), lines, nil
}
