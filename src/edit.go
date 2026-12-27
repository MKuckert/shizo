package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"shizo/src/gate"
)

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

func runEdit(c *cli, args []string) int {
	global, draftPath := false, ""
	_, rc, done := c.parse(args, argSpec{flags: map[string]flagFunc{
		"--global": on(&global),
		"--merge": func(rest []string) (int, error) {
			if draftPath != "" || len(rest) == 0 || rest[0] == "" || strings.HasPrefix(rest[0], "-") {
				return 0, errors.New("--merge needs one FILE")
			}
			draftPath = rest[0]
			return 1, nil
		},
	}})
	if done {
		return rc
	}
	if gate.InSandbox() {
		return c.fail(errInSandbox)
	}
	tier, err := gate.OperatorTier(global)
	if err != nil {
		return c.fail(err)
	}
	if draftPath != "" {
		draft, err := os.ReadFile(draftPath)
		if err != nil {
			return c.fail(printableError(fmt.Errorf("draft unreadable: %w", err)))
		}
		return c.mergeIntoTier(tier, string(draft))
	}

	editor := strings.Fields(cmp.Or(os.Getenv("EDITOR"), os.Getenv("VISUAL")))
	if len(editor) == 0 {
		return c.fail(errors.New("neither $EDITOR nor $VISUAL is set"))
	}
	cmd := exec.Command(editor[0], append(editor[1:], tier.Path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		fmt.Fprintln(c.stdout, "editor exited non-zero — attestation skipped")
		return 0
	}
	if err == nil {
		err = c.attest(tier)
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func printableError(err error) error { return errors.New(escapeHidden(err.Error())) }
