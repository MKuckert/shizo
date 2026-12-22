package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Rule attestation (docs/RULES.md "Attestation", plans/drafts/PLAN-rule-attestation.md).
// Pure normalize/hash/compare helpers — no I/O — so they're unit-testable
// independent of the record store and the loadConfig wiring in rules.go.

const (
	attestSchema = "1"
	normVersion  = "3" // v3: global canonical gains the project-trust line; project canonical gains honored trust lines
)

// tierNorm is one tier's canonical (order/comment/whitespace-independent)
// serialization, ready to hash. trusted is the tier's honored trust dirs: for
// the global tier it feeds the normalized-PATH component; for a project tier
// it is the under-cwd-fenced set that canonicalizeTier emits into the hash.
type tierNorm struct {
	canonical string
	trusted   []string
}

// normalizeTier parses tier content in isolation (independent of any other
// tier) and returns its canonical serialization. Reuses parseTier/parseLine so
// the attestation hash always reflects exactly what the loader would accept.
// gate and baseDir are the global project-trust mode and the project rules
// file's directory; they decide which project trust lines are honored.
func normalizeTier(content string, project bool, gate, baseDir string) (tierNorm, string, bool) {
	cfg := &config{returnMode: "decision", projectTrust: "off"}
	if reason, ok := parseTier(cfg, content, project, gate, baseDir); !ok {
		return tierNorm{}, reason, false
	}
	if !project && cfg.sandboxMode == "" {
		return tierNorm{}, "global tier must declare a sandbox directive (nono or dangerously-none)", false
	}
	return tierNorm{canonical: canonicalizeTier(cfg, project), trusted: cfg.trusted}, "", true
}

// canonicalizeTier serializes a parsed tier deterministically: directives
// (global only) then trust dirs, then allow/deny rules, each group sorted, so
// comment/whitespace/rule-order edits don't change the hash. Sound only because
// evaluation is order-independent (deny > ask > allow, RULES.md §4) — a rule's
// effect never depends on its position relative to other rules of the same
// action. For a project tier cfg.trusted holds only the trust dirs parseLine
// honored under the gate and fence, so every honored `trust` line is part of
// the attested hash; a line the loader ignores changes nothing.
func canonicalizeTier(cfg *config, project bool) string {
	var lines []string
	if !project {
		lines = append(lines, "returntype "+cfg.returnMode)
		lines = append(lines, "sandbox "+cfg.sandboxMode)
		lines = append(lines, "stdin "+cfg.stdinDefault)
		lines = append(lines, "project-trust "+cfg.projectTrust)
	}
	trusted := append([]string{}, cfg.trusted...)
	sort.Strings(trusted)
	// Dedupe: repeated trust lines (or equivalent spellings of the same dir,
	// which parseLine cleans to one path) must not change the hash.
	dedup := trusted[:0:0]
	for _, t := range trusted {
		if len(dedup) == 0 || dedup[len(dedup)-1] != t {
			dedup = append(dedup, t)
		}
	}
	for _, t := range dedup {
		if project {
			// Agent-writable text that `attest --diff` prints: quote it so
			// control characters cannot hide the line from the operator.
			t = strconv.Quote(t)
		}
		lines = append(lines, "trust "+t)
	}
	lines = append(lines, sortedRuleLines(cfg.allowRules)...)
	lines = append(lines, sortedRuleLines(cfg.askRules)...)
	lines = append(lines, sortedRuleLines(cfg.denyRules)...)
	return strings.Join(lines, "\n")
}

func sortedRuleLines(rules []rule) []string {
	lines := make([]string, len(rules))
	for i, r := range rules {
		lines[i] = serializeRule(r)
	}
	sort.Strings(lines)
	return lines
}

// serializeRule reconstructs a rule's canonical text from its tokens (not its
// raw source line), so cosmetic spacing differences don't affect the hash.
// Every literal is strconv.Quote'd and keywords stay bare, so the encoding is
// injective: `allow foo 'a b'` (one arg) and `allow foo a b` (two args) — and a
// literal argument spelled ANY/HAS vs the keyword — never collide. Without this
// a tamper that changes token boundaries would hash identically and pass.
func serializeRule(r rule) string {
	parts := []string{r.action}
	if r.stdinOnly {
		parts = append(parts, "STDIN")
	}
	for _, t := range r.tokens {
		switch t.kind {
		case tokANY:
			parts = append(parts, "ANY")
		case tokHAS:
			parts = append(parts, "HAS")
		default:
			parts = append(parts, strconv.Quote(t.text))
		}
	}
	return strings.Join(parts, " ")
}

func hashCanonical(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// normalizedPath is the live PATH restricted to the trusted-dir set, in PATH
// order — the only PATH-derived surface a resolved command's trust actually
// depends on (RULES.md §6).
func normalizedPath(pathEnv string, trusted []string) string {
	trustSet := map[string]bool{}
	for _, t := range trusted {
		trustSet[filepath.Clean(t)] = true
	}
	var kept []string
	for _, dir := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		// Store the cleaned form so cosmetic differences (a trailing slash at
		// attest-time vs none at run-time) don't spuriously fail the drift check.
		if clean := filepath.Clean(dir); dir != "" && trustSet[clean] {
			kept = append(kept, clean)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

// checkRecord verifies a live-computed norm against a parsed attestation
// record. Returns "" if trusted, else a deny reason. schema/norm-version
// mismatches are treated as a mismatch, never a silent wrong verdict.
func checkRecord(tier string, norm tierNorm, record map[string]string) string {
	if record["schema"] != attestSchema || record["norm-version"] != normVersion {
		return tier + " attestation schema/norm-version mismatch — re-attest"
	}
	if record["rules-hash"] != hashCanonical(norm.canonical) {
		return tier + " rules changed since attestation — re-attest"
	}
	return ""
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

// checkGlobalRecord is checkRecord plus the global tier's trusted-PATH
// snapshot (RULES.md §6). Shared by loadConfig and `attest --diff` so their
// verdicts can't drift.
func checkGlobalRecord(norm tierNorm, record map[string]string, pathEnv string) string {
	if reason := checkRecord("global", norm, record); reason != "" {
		return reason
	}
	if record["normalized-path"] != normalizedPath(pathEnv, norm.trusted) {
		return "PATH (trust-dir subset) changed since global attestation; re-attest with `shizo attest --global`"
	}
	return ""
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

// parseAttestFields reads the bare `key value` header of a record, stopping at
// the `rules` marker. The embedded rules block after it is advisory only
// (never trusted for the verdict), so it is intentionally not parsed here.
func parseAttestFields(content string) map[string]string {
	fields := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "rules" {
			break
		}
		if k, v, ok := strings.Cut(trimmed, " "); ok {
			fields[k] = v
		}
	}
	return fields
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

// globalAttestPath and projectAttestPath locate a tier's record under the
// attestation store (plan: "one file per project ... plus global.attest").
func globalAttestPath(root string) string {
	return filepath.Join(attestDirIn(root), "global.attest")
}

func projectAttestPath(root, absRulesPath string) string {
	sum := sha256.Sum256([]byte(absRulesPath))
	base := filepath.Base(filepath.Dir(absRulesPath))
	return filepath.Join(attestDirIn(root), fmt.Sprintf("%x-%s.attest", sum, base))
}
