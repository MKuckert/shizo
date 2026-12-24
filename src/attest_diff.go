package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// attestDiff returns 0 if the tier matches its record, 1 if not, and 2 on an error.
func (c *cli) attestDiff(tier tierFile, err error) int {
	var cfg *config
	if err == nil {
		cfg, err = tier.read()
	}
	if err != nil {
		c.fail(err)
		return 2
	}
	rec, err := readAttestRecord(tier.recordPath())
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(c.stdout, "--- no attestation record for %s tier\n+++ current %[1]s tier %s\n", cfg.tier(), tier.abs)
		printDiffLines(c.stdout, newColorer(c.stdout), diffLines(nil, cfg.canonical()))
		return 1
	}
	if err != nil {
		c.fail(err)
		return 2
	}

	fmt.Fprintf(c.stdout, "--- attested %s tier (%s by %s)\n+++ current %[1]s tier %[4]s\n",
		cfg.tier(), rec.fields["attested-at"], rec.fields["attested-by"], tier.abs)
	lines := diffLines(rec.rules, cfg.canonical())
	global, globalRec := cfg, rec
	if !tier.global {
		global, globalRec, err = readGlobalAttestation()
	}
	if err == nil {
		lines = append(lines, pathDriftLines(global, globalRec)...)
		err = checkRecord(global, globalRec, os.Getenv("PATH"))
	}
	if err == nil {
		err = checkRecord(cfg, rec, os.Getenv("PATH"))
	}
	printDiffLines(c.stdout, newColorer(c.stdout), lines)

	if v := rec.fields["norm-version"]; v != normVersion {
		fmt.Fprintf(c.stderr, "attest: warning: record uses norm-version %q, current is %q; lines above may differ only in format\n", v, normVersion)
	} else if !rec.intact() {
		fmt.Fprintln(c.stderr, "attest: warning: the record's rules block does not match its hash; the diff above is unreliable")
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func readGlobalAttestation() (*config, attestRecord, error) {
	data, err := os.ReadFile(globalRulesPath())
	if err != nil {
		return nil, attestRecord{}, fmt.Errorf("global rules unreadable: %w", err)
	}
	cfg, err := parseTier(string(data), tierScope{})
	if err != nil {
		return nil, attestRecord{}, fmt.Errorf("global rules failed to normalize for attestation: %w", err)
	}
	rec, err := readAttestRecord(globalAttestPath(operatorRoot()))
	if err != nil {
		return nil, attestRecord{}, notAttested(cfg, err)
	}
	return cfg, rec, nil
}

func pathDriftLines(global *config, rec attestRecord) []string {
	attested, live := rec.fields["normalized-path"], normalizedPath(os.Getenv("PATH"), global.trusted)
	if attested == live {
		return nil
	}
	return []string{"- PATH " + attested, "+ PATH " + live}
}

func printDiffLines(w io.Writer, col colorer, lines []string) {
	for _, l := range lines {
		paint := col.success
		if strings.HasPrefix(l, "- ") {
			paint = col.error
		}
		fmt.Fprintln(w, paint(escapeHidden(l)))
	}
}

// strconv.IsPrint alone passes some characters that render as nothing.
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

// diffLines is Hirschberg's algorithm: a minimal diff in linear memory.
func diffLines(a, b []string) []string {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	mid := len(a) / 2
	at, common := 0, 0
	if mid > 0 {
		before, after := commonLengths(a[:mid], b), commonLengths(reversed(a[mid:]), reversed(b))
		for i := range before {
			if n := before[i] + after[len(b)-i]; n > common {
				at, common = i, n
			}
		}
	} else if len(a) == 1 && slices.Contains(b, a[0]) {
		at = slices.Index(b, a[0])
		return append(prefixed("+ ", b[:at]), prefixed("+ ", b[at+1:])...)
	}
	if common == 0 {
		return append(prefixed("- ", a), prefixed("+ ", b)...)
	}
	return append(diffLines(a[:mid], b[:at]), diffLines(a[mid:], b[at:])...)
}

// commonLengths returns, for every prefix of b, the length of its longest common
// subsequence with a.
func commonLengths(a, b []string) []int {
	row := make([]int, len(b)+1)
	for _, l := range a {
		diagonal := 0
		for i := range b {
			above := row[i+1]
			if l == b[i] {
				row[i+1] = diagonal + 1
			} else {
				row[i+1] = max(above, row[i])
			}
			diagonal = above
		}
	}
	return row
}

func reversed(lines []string) []string {
	out := slices.Clone(lines)
	slices.Reverse(out)
	return out
}

func prefixed(mark string, lines []string) []string {
	var out []string
	for _, l := range lines {
		out = append(out, mark+l)
	}
	return out
}
