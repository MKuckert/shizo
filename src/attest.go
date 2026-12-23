package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// The `attest` subcommand is operator-only, like validate/test/selfcheck: it
// never touches the hook pipeline. It records approval of a rule tier's
// current content so the hook (attest_record.go) can recognise tampering later —
// see plans/drafts/PLAN-rule-attestation.md and docs/RULES.md.

const attestUsage = `shizo attest — record operator approval of a rule tier.

usage: shizo attest --global
       shizo attest [FILE]
       shizo attest --diff [--global | FILE]

--global attests the resolved global tier ($SHIZO_DIR/global/rules),
snapshotting the live PATH intersected with the trust-dir set alongside the
rules hash. With no --global, attests the project tier at FILE (default:
<cwd>/.shizo).

Run this outside the sandbox, after reviewing the rules. The hook recomputes
the hash on every command and denies everything on any divergence. A project
tier's hash covers its honored trust lines, which depend on the global
project-trust gate. Writes to $SHIZO_DIR/attestations/. Never touches the hook
pipeline.

--diff writes nothing and works inside the sandbox: it prints the tier's
changes since its attestation as "- " (attested) and "+ " (current) lines in
normalized form, plus changes to the global tier's trusted PATH. Exit 0 = the
tier matches its record, 1 = it doesn't (changed, unattested, stale record,
PATH drift, or — for a project tier — an unattested global tier), 2 = error.`

func runAttest(args []string, stdout, stderr io.Writer) int {
	global, diff := false, false
	var file string
	for _, a := range args {
		switch {
		case a == "--global":
			global = true
		case a == "--diff":
			diff = true
		case a == "-h" || a == "--help":
			fmt.Fprintln(stdout, attestUsage)
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "attest: unknown flag %q\n\n%s\n", a, attestUsage)
			return 2
		case file == "":
			file = a
		default:
			fmt.Fprintf(stderr, "attest: too many arguments\n\n%s\n", attestUsage)
			return 2
		}
	}
	if global && file != "" {
		fmt.Fprintf(stderr, "attest: FILE is not allowed with --global\n\n%s\n", attestUsage)
		return 2
	}

	// attest writes to $SHIZO_DIR/attestations/, outside the sandbox's
	// writable set — the raw os error is opaque, so bail early with a hint.
	// --diff only reads, so it works in-sandbox too.
	if !diff && os.Getenv("NONO_CAP_FILE") != "" {
		fmt.Fprintln(stderr, "attest: this command must be run outside the sandbox")
		return 1
	}

	path := file
	if global {
		path = globalRulesPath()
	} else if path == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "attest: %s\n", err)
			if diff {
				return 2 // 1 means "would deny" under --diff
			}
			return 1
		}
		path = projectRulesPathFor(cwd)
	}

	if diff {
		return attestDiff(path, global, stdout, stderr)
	}

	tier, recordPath, err := attestPath(path, global)
	if err != nil {
		fmt.Fprintf(stderr, "attest: %s\n", err)
		return 1
	}
	printAttested(stdout, tier, path, recordPath)
	return 0
}

// printAttested prints the shared success line for `attest` and `edit`, so
// the two commands' output stays in lockstep.
func printAttested(stdout io.Writer, tier, path, recordPath string) {
	col := newColorer(stdout)
	fmt.Fprintln(stdout, col.success(fmt.Sprintf("attested %s tier %s -> %s", tier, path, recordPath)))
}
