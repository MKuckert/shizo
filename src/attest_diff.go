package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// `shizo attest --diff`: shows the operator what changed since a tier was
// attested. Display only — the hook never runs it, and its exit code comes from
// the same checks the hook uses (attest_verify.go).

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
	norm, reason, ok := normalizeTier(string(data), tierScope{})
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
		l = escapeHidden(l)
		if strings.HasPrefix(l, "- ") {
			l = col.error(l)
		} else {
			l = col.success(l)
		}
		fmt.Fprintln(w, l)
	}
}

// escapeHidden spells out every character that a terminal would act on or not
// show, so that agent-writable text cannot hide or rewrite what the operator
// approves. strconv.IsPrint alone passes some that render as nothing.
func escapeHidden(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if (r == utf8.RuneError && n == 1) || !strconv.IsPrint(r) ||
			unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			b.WriteString(strings.Trim(strconv.QuoteToASCII(s[:n]), `"`))
		} else {
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String()
}

// diffLines returns a minimal set of changed lines between two canonical
// forms, removals as "- line" and additions as "+ line", in order. Myers'
// linear-space O(ND) diff (the one GNU diff and git use): the current tier is
// agent-writable, so memory must stay O(N+M), never an N×M table.
func diffLines(attested, current []string) []string {
	var out []string
	diffRange(attested, current, &out)
	return out
}

// diffRange trims the common prefix and suffix, then splits at a middle-snake
// point and recurses. After trimming, both sides non-empty implies an edit
// distance of at least 2, so each half is strictly smaller and recursion ends.
func diffRange(a, b []string, out *[]string) {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	x, y := -1, -1
	if len(a) > 0 && len(b) > 0 {
		x, y = middleSnake(a, b)
	}
	if x < 0 {
		// One side is empty, or nothing is shared: all removals, then additions.
		for _, l := range a {
			*out = append(*out, "- "+l)
		}
		for _, l := range b {
			*out = append(*out, "+ "+l)
		}
		return
	}
	diffRange(a[:x], b[:y], out)
	diffRange(a[x:], b[y:], out)
}

// middleSnake runs the forward and reverse Myers searches until their
// D-paths overlap and returns that point on an optimal edit path, or (-1, -1)
// when a and b share no line. Two diagonal vectors of len(a)+len(b) entries
// are the only allocation. Ported from diff-match-patch's bisect.
func middleSnake(a, b []string) (int, int) {
	n, m := len(a), len(b)
	maxD := (n + m + 1) / 2
	off, vLen := maxD, 2*maxD+2 // +2: room for v[off±(d+1)], also when maxD is 1
	v1, v2 := make([]int, vLen), make([]int, vLen)
	for i := range v1 {
		v1[i], v2[i] = -1, -1
	}
	v1[off+1], v2[off+1] = 0, 0
	delta := n - m
	front := delta%2 != 0 // odd delta: the forward search detects the overlap
	k1start, k1end, k2start, k2end := 0, 0, 0, 0
	for d := 0; d < maxD; d++ {
		for k1 := -d + k1start; k1 <= d-k1end; k1 += 2 {
			i := off + k1
			var x1 int
			if k1 == -d || (k1 != d && v1[i-1] < v1[i+1]) {
				x1 = v1[i+1]
			} else {
				x1 = v1[i-1] + 1
			}
			y1 := x1 - k1
			for x1 < n && y1 < m && a[x1] == b[y1] {
				x1, y1 = x1+1, y1+1
			}
			v1[i] = x1
			switch {
			case x1 > n:
				k1end += 2 // ran off the right edge
			case y1 > m:
				k1start += 2 // ran off the bottom edge
			case front:
				if j := off + delta - k1; j >= 0 && j < vLen && v2[j] != -1 && x1 >= n-v2[j] {
					return x1, y1
				}
			}
		}
		for k2 := -d + k2start; k2 <= d-k2end; k2 += 2 {
			i := off + k2
			var x2 int
			if k2 == -d || (k2 != d && v2[i-1] < v2[i+1]) {
				x2 = v2[i+1]
			} else {
				x2 = v2[i-1] + 1
			}
			y2 := x2 - k2
			for x2 < n && y2 < m && a[n-x2-1] == b[m-y2-1] {
				x2, y2 = x2+1, y2+1
			}
			v2[i] = x2
			switch {
			case x2 > n:
				k2end += 2
			case y2 > m:
				k2start += 2
			case !front:
				if j := off + delta - k2; j >= 0 && j < vLen && v1[j] != -1 {
					if x1 := v1[j]; x1 >= n-x2 {
						return x1, off + x1 - j
					}
				}
			}
		}
	}
	return -1, -1
}

// pathDriftLines renders a global record's trusted-PATH snapshot against the
// live one as diff lines, or nothing when they match.
func pathDriftLines(norm tierNorm, record map[string]string, pathEnv string) []string {
	rec, live := record["normalized-path"], normalizedPath(pathEnv, norm.trusted)
	if rec == live {
		return nil
	}
	return []string{"- PATH " + rec, "+ PATH " + live}
}

// parseAttestRules returns the advisory canonical rules block after a record's
// `rules` marker, one canonical line per entry. Advisory only — `attest --diff`
// displays it, the verdict never reads it.
func parseAttestRules(content string) []string {
	_, block, ok := strings.Cut(content, "\nrules\n")
	if !ok {
		return nil
	}
	block = strings.TrimSuffix(block, "\n")
	if block == "" {
		return nil
	}
	return strings.Split(block, "\n")
}
