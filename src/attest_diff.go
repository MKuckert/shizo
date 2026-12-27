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

	"shizo/src/gate"
)

func (c *cli) attestDiff(tier gate.TierFile, err error) int {
	var parsed *gate.Tier
	if err == nil {
		parsed, err = tier.Read()
	}
	if err != nil {
		c.fail(err)
		return 2
	}
	rec, err := gate.ReadAttestRecord(tier.RecordPath())
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(c.stdout, "--- no attestation record for %s tier\n+++ current %[1]s tier %s\n", parsed.Name(), tier.Abs)
		printDiffLines(c.stdout, newColorer(c.stdout), diffLines(nil, parsed.Canonical()))
		return 1
	}
	if err != nil {
		c.fail(err)
		return 2
	}

	fmt.Fprintf(c.stdout, "--- attested %s tier (%s by %s)\n+++ current %[1]s tier %[4]s\n",
		parsed.Name(), rec.Fields["attested-at"], rec.Fields["attested-by"], tier.Abs)
	lines := diffLines(rec.Rules, parsed.Canonical())
	global, globalRec := parsed, rec
	if !tier.Global {
		global, globalRec, err = gate.ReadGlobalAttestation()
	}
	if err == nil {
		lines = append(lines, pathDriftLines(global, globalRec)...)
		err = gate.CheckRecord(global, globalRec, os.Getenv("PATH"))
	}
	if err == nil {
		err = gate.CheckRecord(parsed, rec, os.Getenv("PATH"))
	}
	printDiffLines(c.stdout, newColorer(c.stdout), lines)

	if v := rec.Fields["norm-version"]; v != gate.NormVersion {
		fmt.Fprintf(c.stderr, "attest: warning: record uses norm-version %q, current is %q; lines above may differ only in format\n", v, gate.NormVersion)
	} else if !rec.Intact() {
		fmt.Fprintln(c.stderr, "attest: warning: the record's rules block does not match its hash; the diff above is unreliable")
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func pathDriftLines(global *gate.Tier, rec gate.AttestRecord) []string {
	attested, live := rec.Fields["normalized-path"], gate.NormalizedPath(os.Getenv("PATH"), global.Trusted)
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
