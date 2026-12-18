package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The `attest` subcommand is operator-only, like validate/test/selfcheck: it
// never touches the hook pipeline. It records approval of a rule tier's
// current content so loadConfig (src/rules.go) can recognise tampering later —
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
the hash on every command and denies everything on any divergence. Writes to
$SHIZO_DIR/attestations/. Never touches the hook pipeline.

--diff writes nothing and works inside the sandbox: it prints the tier's
changes since its attestation as "- " (attested) and "+ " (current) lines in
normalized form, plus the trusted PATH for the global tier. Exit 0 = the hook
trusts the tier, 1 = it denies (changed, unattested, or stale record),
2 = error.`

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

// attestDiff prints how the tier at path differs from its attestation record:
// the canonical rules (the record's advisory block vs the live normalization)
// and, for the global tier, the trusted-PATH snapshot. The exit code is the
// loader's verdict, not the diff's: 0 = the hook would trust this tier,
// 1 = it would deny, 2 = error. Read-only — writes nothing.
func attestDiff(path string, global bool, stdout, stderr io.Writer) int {
	tier := "project"
	if global {
		tier = "global"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "attest: unreadable: %s: %s\n", path, err)
		return 2
	}
	norm, reason, ok := normalizeTier(string(data), !global)
	if !ok {
		fmt.Fprintf(stderr, "attest: %s\n", reason)
		return 2
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(stderr, "attest: %s\n", err)
		return 2
	}
	root := installRoot()
	recordPath := projectAttestPath(root, abs)
	if global {
		recordPath = globalAttestPath(root)
	}

	var current []string
	if norm.canonical != "" {
		current = strings.Split(norm.canonical, "\n")
	}
	recData, err := os.ReadFile(recordPath)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stdout, "--- no attestation record for %s tier\n+++ current %s tier %s\n", tier, tier, abs)
		printLines(stdout, diffLines(nil, current))
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "attest: %s\n", err)
		return 2
	}
	record := parseAttestFields(string(recData))
	attested := parseAttestRules(string(recData))

	fmt.Fprintf(stdout, "--- attested %s tier (%s by %s)\n+++ current %s tier %s\n",
		tier, record["attested-at"], record["attested-by"], tier, abs)
	lines := diffLines(attested, current)
	// Same checks, same order as loadConfig's attestation verdict (rules.go).
	verdict := checkRecord(tier, norm, record)
	if global {
		live := normalizedPath(os.Getenv("PATH"), norm.trusted)
		if rec := record["normalized-path"]; rec != live {
			lines = append(lines, "- PATH "+rec, "+ PATH "+live)
			if verdict == "" {
				verdict = "PATH (trust-dir subset) changed since global attestation"
			}
		}
	}
	printLines(stdout, lines)

	// The verdict trusts the hash, never the advisory block: a hand-edited
	// record shows a misleading diff, so say so.
	if hashCanonical(strings.Join(attested, "\n")) != record["rules-hash"] {
		fmt.Fprintln(stderr, "attest: warning: the record's rules block does not match its hash; the diff above is unreliable")
	}
	if verdict != "" {
		fmt.Fprintf(stderr, "attest: %s\n", verdict)
		return 1
	}
	return 0
}

func printLines(w io.Writer, lines []string) {
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
}

// printAttested prints the shared success line for `attest` and `edit`, so
// the two commands' output stays in lockstep.
func printAttested(stdout io.Writer, tier, path, recordPath string) {
	col := newColorer(stdout)
	fmt.Fprintln(stdout, col.success(fmt.Sprintf("attested %s tier %s -> %s", tier, path, recordPath)))
}

// attestPath records operator approval of the tier at path (global or project)
// and returns its name and the record's path. `attest` and `edit` share this
// one read → normalize → hash → write code path, so an edit's attestation is
// byte-identical to what a manual attest would write.
func attestPath(path string, global bool) (tier, recordPath string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", fmt.Errorf("unreadable: %s: %s", path, err)
	}

	norm, reason, ok := normalizeTier(string(data), !global)
	if !ok {
		return "", "", errors.New(reason)
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}

	tier = "project"
	root := installRoot()
	recordPath = projectAttestPath(root, abs)
	fields := map[string]string{}
	if global {
		tier = "global"
		recordPath = globalAttestPath(root)
		fields["normalized-path"] = normalizedPath(os.Getenv("PATH"), norm.trusted)
	}
	fields["schema"] = attestSchema
	fields["tier"] = tier
	fields["norm-version"] = normVersion
	fields["rules-path"] = abs
	fields["rules-hash"] = hashCanonical(norm.canonical)
	fields["attested-at"] = time.Now().UTC().Format(time.RFC3339)
	fields["attested-by"] = attestedBy()

	if err := writeAttestRecord(recordPath, fields, norm.canonical); err != nil {
		return "", "", err
	}
	return tier, recordPath, nil
}

func attestedBy() string {
	user := os.Getenv("USER")
	if user == "" {
		user = "unknown"
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		return user + "@" + host
	}
	return user
}

// attestFieldOrder controls header key order in written records for readable
// diffs; unset fields are skipped.
var attestFieldOrder = []string{
	"schema", "tier", "norm-version", "rules-path", "rules-hash",
	"attested-at", "attested-by", "normalized-path",
}

// writeAttestRecord writes one record: an ordered `key value` header, a `rules`
// marker, then the (advisory-only) canonical rules block.
func writeAttestRecord(path string, fields map[string]string, rulesBlock string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for _, k := range attestFieldOrder {
		if v, ok := fields[k]; ok {
			fmt.Fprintf(&b, "%s %s\n", k, v)
		}
	}
	b.WriteString("rules\n")
	if rulesBlock != "" {
		b.WriteString(rulesBlock)
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// readAttestRecord reads and parses one record's header fields.
func readAttestRecord(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseAttestFields(string(data)), nil
}
