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

const (
	attestSchema = "1"
	normVersion  = "3"
)

type tierNorm struct {
	canonical string
	trusted   []string
}

func normalizeTier(content string, sc tierScope) (tierNorm, string, bool) {
	cfg := newConfig()
	if reason, ok := parseTier(cfg, content, sc); !ok {
		return tierNorm{}, reason, false
	}
	if !sc.project && cfg.sandboxMode == "" {
		return tierNorm{}, "global tier must declare a sandbox directive (nono or dangerously-none)", false
	}
	return tierNorm{canonical: canonicalizeTier(cfg, sc.project), trusted: cfg.trusted}, "", true
}

func canonicalizeTier(cfg *config, project bool) string {
	var lines []string
	if !project {
		lines = append(lines, "returntype "+cfg.returnMode)
		lines = append(lines, "sandbox "+cfg.sandboxMode)
		lines = append(lines, "stdin "+cfg.stdinDefault)
		lines = append(lines, "project-trust "+string(cfg.projectTrust))
	}
	trusted := append([]string{}, cfg.trusted...)
	sort.Strings(trusted)
	dedup := trusted[:0:0]
	for _, t := range trusted {
		if len(dedup) == 0 || dedup[len(dedup)-1] != t {
			dedup = append(dedup, t)
		}
	}
	for _, t := range dedup {
		if project {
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
	if r.reason != "" {
		parts = append(parts, "reason", strconv.Quote(r.reason))
	}
	return strings.Join(parts, " ")
}

func hashCanonical(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func normalizedPath(pathEnv string, trusted []string) string {
	trustSet := map[string]bool{}
	for _, t := range trusted {
		trustSet[filepath.Clean(t)] = true
	}
	var kept []string
	for _, dir := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		if clean := filepath.Clean(dir); dir != "" && trustSet[clean] {
			kept = append(kept, clean)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func checkRecord(tier string, norm tierNorm, record map[string]string) string {
	if record["schema"] != attestSchema || record["norm-version"] != normVersion {
		return tier + " attestation schema/norm-version mismatch — re-attest"
	}
	if record["rules-hash"] != hashCanonical(norm.canonical) {
		return tier + " rules changed since attestation — re-attest"
	}
	return ""
}

func checkGlobalRecord(norm tierNorm, record map[string]string, pathEnv string) string {
	if reason := checkRecord("global", norm, record); reason != "" {
		return reason
	}
	if record["normalized-path"] != normalizedPath(pathEnv, norm.trusted) {
		return "PATH (trust-dir subset) changed since global attestation; re-attest with `shizo attest --global`"
	}
	return ""
}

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

func globalAttestPath(root string) string {
	return filepath.Join(attestDirIn(root), "global.attest")
}

func projectAttestPath(root, absRulesPath string) string {
	sum := sha256.Sum256([]byte(absRulesPath))
	base := filepath.Base(filepath.Dir(absRulesPath))
	return filepath.Join(attestDirIn(root), fmt.Sprintf("%x-%s.attest", sum, base))
}
