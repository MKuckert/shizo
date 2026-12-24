package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	attestSchema = "1"
	normVersion  = "3"
)

func (c *config) tier() string {
	if c.project {
		return "project"
	}
	return "global"
}

// canonical spells one tier, before a merge, without what does not affect a decision.
func (c *config) canonical() []string {
	var lines []string
	if !c.project {
		lines = append(lines, "returntype "+c.returnMode, "sandbox "+c.sandboxMode,
			"stdin "+c.stdinDefault, "project-trust "+c.projectTrust)
	}
	for _, dir := range slices.Compact(slices.Sorted(slices.Values(c.trusted))) {
		if c.project {
			dir = strconv.Quote(dir)
		}
		lines = append(lines, "trust "+dir)
	}
	for _, verb := range []string{verbAllow, verbAsk, verbDeny} {
		var rules []string
		for _, r := range c.rules[verb] {
			rules = append(rules, r.canonical())
		}
		slices.Sort(rules)
		lines = append(lines, rules...)
	}
	return lines
}

func (r rule) canonical() string {
	s := r.action + " " + r.key()
	if r.reason != "" {
		s += " reason " + strconv.Quote(r.reason)
	}
	return s
}

// key is equal for rules that match the same commands with the same words.
func (r rule) key() string { return r.format(strconv.Quote) }

func hashCanonical(canonical []string) string {
	sum := sha256.Sum256([]byte(strings.Join(canonical, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func normalizedPath(pathEnv string, trusted []string) string {
	var kept []string
	for _, dir := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		if dir != "" && dirTrusted(dir, trusted) {
			kept = append(kept, filepath.Clean(dir))
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

type attestRecord struct {
	fields map[string]string
	rules  []string
}

func (rec attestRecord) current() bool {
	return rec.fields["schema"] == attestSchema && rec.fields["norm-version"] == normVersion
}

// intact reports whether the readable rules are the ones the hash stands for.
func (rec attestRecord) intact() bool {
	return hashCanonical(rec.rules) == rec.fields["rules-hash"]
}

func checkRecord(cfg *config, rec attestRecord, pathEnv string) error {
	switch {
	case !rec.current():
		return errors.New(cfg.tier() + " attestation schema/norm-version mismatch — re-attest")
	case rec.fields["rules-hash"] != hashCanonical(cfg.canonical()):
		return errors.New(cfg.tier() + " rules changed since attestation — re-attest")
	case !cfg.project && rec.fields["normalized-path"] != normalizedPath(pathEnv, cfg.trusted):
		return errors.New("PATH (trust-dir subset) changed since global attestation; re-attest with `shizo attest --global`")
	}
	return nil
}

func parseAttestRecord(content string) attestRecord {
	rec := attestRecord{fields: map[string]string{}}
	for _, line := range strings.Split(content, "\n") {
		if skipLine(line) {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "rules" {
			break
		}
		if k, v, ok := strings.Cut(line, " "); ok {
			rec.fields[k] = v
		}
	}
	if _, block, _ := strings.Cut(content, "\nrules\n"); block != "" && block != "\n" {
		rec.rules = strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	}
	return rec
}

func globalAttestPath(root string) string {
	return filepath.Join(attestDirIn(root), "global.attest")
}

func projectAttestPath(root, absRulesPath string) string {
	sum := sha256.Sum256([]byte(absRulesPath))
	base := filepath.Base(filepath.Dir(absRulesPath))
	return filepath.Join(attestDirIn(root), fmt.Sprintf("%x-%s.attest", sum, base))
}
