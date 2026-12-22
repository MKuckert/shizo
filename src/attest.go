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

// attestDiff prints how the tier at path differs from its attestation record:
// the canonical rules (the record's advisory block vs the live normalization)
// and the global trusted-PATH snapshot (for a project tier too, which the hook
// only trusts behind an attested global tier). The exit code is that record
// check, not the diff's: 0 = it passes, 1 = it fails, 2 = error. The store
// probe and dangerously-none are out of scope — docs/RULES.md "Attestation".
// Read-only — writes nothing.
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
	abs, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(stderr, "attest: %s\n", err)
		return 2
	}
	norm, reason, ok := normalizeForAttest(string(data), abs, global)
	if !ok {
		fmt.Fprintf(stderr, "attest: %s\n", reason)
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
		printDiffLines(stdout, newColorer(stdout), diffLines(nil, current))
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
	pathEnv := os.Getenv("PATH")
	var verdict string
	if global {
		verdict = checkGlobalRecord(norm, record, pathEnv)
		lines = append(lines, pathDriftLines(norm, record, pathEnv)...)
	} else {
		// The hook trusts a project tier only once the global record and its
		// PATH snapshot pass (verifyAttestation), so check and show those too.
		gNorm, gRecord, gReason := readGlobalAttestation(root)
		if gReason == "" {
			gReason = checkGlobalRecord(gNorm, gRecord, pathEnv)
			lines = append(lines, pathDriftLines(gNorm, gRecord, pathEnv)...)
		}
		verdict = gReason
		if verdict == "" {
			verdict = checkRecord(tier, norm, record)
		}
	}
	printDiffLines(stdout, newColorer(stdout), lines)

	// The verdict trusts the hash, never the advisory block, so flag a block
	// the diff can't be read from at face value.
	switch {
	case record["norm-version"] != normVersion:
		fmt.Fprintf(stderr, "attest: warning: record uses norm-version %q, current is %q; lines above may differ only in format\n",
			record["norm-version"], normVersion)
	case hashCanonical(strings.Join(attested, "\n")) != record["rules-hash"]:
		fmt.Fprintln(stderr, "attest: warning: the record's rules block does not match its hash; the diff above is unreliable")
	}
	if verdict != "" {
		fmt.Fprintf(stderr, "attest: %s\n", verdict)
		return 1
	}
	return 0
}

// readGlobalAttestation loads the global tier's normalization and record for
// a project-tier diff. A non-empty reason mirrors verifyAttestation's deny.
func readGlobalAttestation(root string) (tierNorm, map[string]string, string) {
	data, err := os.ReadFile(globalRulesPath())
	if err != nil {
		return tierNorm{}, nil, "global rules unreadable: " + err.Error()
	}
	norm, reason, ok := normalizeTier(string(data), false, "", "")
	if !ok {
		return tierNorm{}, nil, "global rules failed to normalize for attestation: " + reason
	}
	record, err := readAttestRecord(globalAttestPath(root))
	if err != nil {
		return tierNorm{}, nil, "global rules not attested (" + err.Error() + "); run `shizo attest --global`"
	}
	return norm, record, ""
}

// printDiffLines writes one diff line per output line: removals red,
// additions green when col is enabled (TTY, no NO_COLOR).
func printDiffLines(w io.Writer, col colorer, lines []string) {
	for _, l := range lines {
		if strings.HasPrefix(l, "- ") {
			l = col.error(l)
		} else {
			l = col.success(l)
		}
		fmt.Fprintln(w, l)
	}
}

// printAttested prints the shared success line for `attest` and `edit`, so
// the two commands' output stays in lockstep.
func printAttested(stdout io.Writer, tier, path, recordPath string) {
	col := newColorer(stdout)
	fmt.Fprintln(stdout, col.success(fmt.Sprintf("attested %s tier %s -> %s", tier, path, recordPath)))
}

// normalizeForAttest normalizes the tier at abs as the hook would load it: a
// project tier's honored trust lines depend on the global project-trust gate
// and the file's own directory (the fence base).
func normalizeForAttest(content, abs string, global bool) (tierNorm, string, bool) {
	if global {
		return normalizeTier(content, false, "", "")
	}
	return normalizeTier(content, true, projectTrustGateFor(globalRulesPath()), filepath.Dir(abs))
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

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}

	norm, reason, ok := normalizeForAttest(string(data), abs, global)
	if !ok {
		return "", "", errors.New(reason)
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
