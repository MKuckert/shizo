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

	overridePrefix        = "overrides "
	removedStdinDirective = "stdin "
)

func (t *Tier) Name() string {
	if t.project {
		return "project"
	}
	return "global"
}

func (t *Tier) Canonical() []string {
	var lines []string
	if !t.project {
		lines = append(lines, "returntype "+t.ReturnMode, "sandbox "+t.SandboxMode,
			removedStdinDirective, "project-trust "+t.projectTrust)
	}
	if t.unmatchedVerb != "" {
		lines = append(lines, "default "+t.unmatchedVerb)
	}
	for _, dir := range slices.Compact(slices.Sorted(slices.Values(t.Trusted))) {
		if t.project {
			dir = strconv.Quote(dir)
		}
		lines = append(lines, "trust "+dir)
	}
	for _, verb := range []string{VerbAllow, VerbAsk, VerbDeny} {
		var rules []string
		for _, r := range t.Rules[verb] {
			rules = append(rules, r.canonical())
		}
		slices.Sort(rules)
		lines = append(lines, rules...)
	}
	for _, o := range t.SortedOverrides() {
		lines = append(lines, overridePrefix+overrideID(o.Global))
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

func normalizedPath(pathEnv string, trusted []string) string {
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

func checkRecord(tier *Tier, rec AttestRecord, pathEnv string) error {
	switch {
	case !rec.Current():
		return errOutdatedRecord(tier)
	case rec.Fields["rules-hash"] != hashCanonical(tier.Canonical()):
		return errRulesChanged(tier)
	case !tier.project && rec.Fields["normalized-path"] != normalizedPath(pathEnv, tier.Trusted):
		return errors.New("PATH (trust-dir subset) changed since global attestation; re-attest with `shizo attest --global`")
	}
	return nil
}

func checkOwnRules(tierWithoutOverrides *Tier, rec AttestRecord) error {
	switch {
	case !rec.Current():
		return errOutdatedRecord(tierWithoutOverrides)
	case rec.Intact() && !slices.Equal(rec.rulesWithoutOverrides(), tierWithoutOverrides.Canonical()):
		return errRulesChanged(tierWithoutOverrides)
	}
	return nil
}

func (rec AttestRecord) rulesWithoutOverrides() []string {
	return slices.DeleteFunc(slices.Clone(rec.Rules), func(line string) bool { return strings.HasPrefix(line, overridePrefix) })
}

func errOutdatedRecord(tier *Tier) error {
	return errors.New(tier.Name() + " attestation schema/norm-version mismatch — re-attest")
}

func errRulesChanged(tier *Tier) error {
	return errors.New(tier.Name() + " rules changed since attestation — re-attest")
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
