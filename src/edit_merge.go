package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The I/O half of `shizo edit --merge` (docs/RULES.md "Attestation"): confirm a
// merge with the operator, write the tier, attest it. merge.go is the pure half.

// confirmTerminal returns the input a confirmation is read from. ok is false
// unless the operator can both see the diff and answer it. Var so tests can
// supply an answer; the binary has no flag or variable that does.
var confirmTerminal = func(stdout io.Writer) (in io.Reader, ok bool) {
	return os.Stdin, isTerminal(os.Stdin) && isTerminal(stdout)
}

// confirm asks on the terminal; anything but a full line saying yes is a no.
// Input typed or pasted before the question is dropped, since it cannot be an
// answer to it: a pasted command may carry a second line saying "y".
func confirm(in io.Reader, stdout io.Writer, question string) bool {
	if f, ok := in.(*os.File); ok {
		if err := flushInput(f); err != nil {
			fmt.Fprintf(stdout, "cannot discard earlier terminal input: %s\n", err)
			return false
		}
	}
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
	var tier, recordPath string
	if global {
		tier, recordPath = "global", globalAttestPath(installRoot())
	} else {
		tier, recordPath = "project", projectAttestPath(installRoot(), abs)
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
