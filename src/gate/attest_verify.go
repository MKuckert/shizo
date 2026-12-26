package gate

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
	NormVersion  = "3"
)

func (c *Config) Tier() string {
	if c.project {
		return "project"
	}
	return "global"
}

func (c *Config) Canonical() []string {
	var lines []string
	if !c.project {
		lines = append(lines, "returntype "+c.ReturnMode, "sandbox "+c.SandboxMode,
			"stdin "+c.StdinDefault, "project-trust "+c.projectTrust)
	}
	if c.unmatchedVerb != "" {
		lines = append(lines, "default "+c.unmatchedVerb)
	}
	for _, dir := range slices.Compact(slices.Sorted(slices.Values(c.Trusted))) {
		if c.project {
			dir = strconv.Quote(dir)
		}
		lines = append(lines, "trust "+dir)
	}
	for _, verb := range []string{VerbAllow, VerbAsk, VerbDeny} {
		var rules []string
		for _, r := range c.Rules[verb] {
			rules = append(rules, r.canonical())
		}
		slices.Sort(rules)
		lines = append(lines, rules...)
	}
	for _, o := range c.SortedOverrides() {
		lines = append(lines, "overrides "+OverrideID(o.Global))
	}
	return lines
}

func (r Rule) canonical() string {
	s := r.Action + " " + r.Key()
	if r.Reason != "" {
		s += " reason " + strconv.Quote(r.Reason)
	}
	return s
}

func (r Rule) Key() string { return r.format(strconv.Quote) }

func hashCanonical(canonical []string) string {
	sum := sha256.Sum256([]byte(strings.Join(canonical, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func NormalizedPath(pathEnv string, trusted []string) string {
	var kept []string
	for _, dir := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		if dir != "" && dirTrusted(dir, trusted) {
			kept = append(kept, filepath.Clean(dir))
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

type AttestRecord struct {
	Fields map[string]string
	Rules  []string
}

func (rec AttestRecord) Current() bool {
	return rec.Fields["schema"] == attestSchema && rec.Fields["norm-version"] == NormVersion
}

func (rec AttestRecord) Intact() bool {
	return hashCanonical(rec.Rules) == rec.Fields["rules-hash"]
}

func CheckRecord(cfg *Config, rec AttestRecord, pathEnv string) error {
	switch {
	case !rec.Current():
		return errors.New(cfg.Tier() + " attestation schema/norm-version mismatch — re-attest")
	case rec.Fields["rules-hash"] != hashCanonical(cfg.Canonical()):
		return errors.New(cfg.Tier() + " rules changed since attestation — re-attest")
	case !cfg.project && rec.Fields["normalized-path"] != NormalizedPath(pathEnv, cfg.Trusted):
		return errors.New("PATH (trust-dir subset) changed since global attestation; re-attest with `shizo attest --global`")
	}
	return nil
}

func parseAttestRecord(content string) AttestRecord {
	rec := AttestRecord{Fields: map[string]string{}}
	for _, line := range strings.Split(content, "\n") {
		if SkipLine(line) {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "rules" {
			break
		}
		if k, v, ok := strings.Cut(line, " "); ok {
			rec.Fields[k] = v
		}
	}
	if _, block, _ := strings.Cut(content, "\nrules\n"); block != "" && block != "\n" {
		rec.Rules = strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	}
	return rec
}

func globalAttestPath(root string) string {
	return filepath.Join(AttestDirIn(root), "global.attest")
}

func projectAttestPath(root, absRulesPath string) string {
	sum := sha256.Sum256([]byte(absRulesPath))
	base := filepath.Base(filepath.Dir(absRulesPath))
	return filepath.Join(AttestDirIn(root), fmt.Sprintf("%x-%s.attest", sum, base))
}
