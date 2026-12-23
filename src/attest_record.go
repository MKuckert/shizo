package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The I/O half of attestation (docs/RULES.md "Attestation"): the check the hook
// runs on every command, and the one code path that writes a record. The pure
// comparison is in attest_verify.go.

// verifyAttestation checks the loaded tiers against operator-recorded
// attestations. Trusted iff the global record matches and, when a project
// tier is present, its record also matches and the live normalized-PATH still
// matches the global record's snapshot. No project file -> nothing to verify
// for it (§ of the plan: "No project file ⇒ nothing to attest").
func verifyAttestation(cfg *config, globalData []byte, projectPath string, projectData []byte, projectPresent bool, root string) string {
	// Probe store writability before trusting any records. Only meaningful
	// inside the sandbox — outside it (tests, operator commands) everything
	// is writable regardless of the profile.
	if os.Getenv("NONO_CAP_FILE") != "" {
		attestDir := attestDirIn(root)
		if ok, detail := probeStoreReadOnly(attestDir); !ok {
			return "attestation store is writable in-sandbox: " + detail +
				" — records are forgeable, re-check the sandbox profile"
		}
	}

	gNorm, reason, ok := normalizeTier(string(globalData), tierScope{})
	if !ok {
		return "global rules failed to normalize for attestation: " + reason
	}
	gRecord, err := readAttestRecord(globalAttestPath(root))
	if err != nil {
		return "global rules not attested (" + err.Error() + "); run `shizo attest --global`"
	}
	if reason := checkGlobalRecord(gNorm, gRecord, os.Getenv("PATH")); reason != "" {
		return reason
	}

	if !projectPresent {
		return ""
	}
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return "project rules path: " + err.Error()
	}
	// The project canonical must honor the same gate and fence the loader used,
	// or an attacker-added trust line would fall outside the attested hash.
	pNorm, reason, ok := normalizeTier(string(projectData), projectScope(cfg.projectTrust, abs))
	if !ok {
		return "project rules failed to normalize for attestation: " + reason
	}
	pRecord, err := readAttestRecord(projectAttestPath(root, abs))
	if err != nil {
		return "project rules not attested (" + err.Error() + "); run `shizo attest`"
	}
	return checkRecord("project", pNorm, pRecord)
}

// probeStoreReadOnly verifies the attestation store cannot be tampered with:
// (1) existing records can't be overwritten, (2) new files can't be created,
// (3) the parent can't be renamed away.
func probeStoreReadOnly(attestDir string) (ok bool, detail string) {
	entries, err := os.ReadDir(attestDir)
	if err != nil {
		return false, "cannot read attestations/: " + err.Error()
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".attest" {
			continue
		}
		f, err := os.OpenFile(filepath.Join(attestDir, e.Name()), os.O_WRONLY, 0)
		if err == nil {
			f.Close()
			return false, "attestations/ is writable (overwrite succeeded)"
		}
		break
	}
	tmp := filepath.Join(attestDir, fmt.Sprintf(".probe-create-%d", os.Getpid()))
	f, err := os.Create(tmp)
	if err == nil {
		f.Close()
		os.Remove(tmp)
		return false, "attestations/ is writable (create succeeded)"
	}
	parent := filepath.Dir(attestDir)
	ptmp := filepath.Join(parent, fmt.Sprintf(".probe-parent-%d", os.Getpid()))
	pf, err := os.Create(ptmp)
	if err == nil {
		pf.Close()
		os.Remove(ptmp)
		return false, "attestations/ parent is writable (rename attack possible)"
	}
	return true, "store is read-only"
}

// projectTrustGateFor parses the resolved global tier and returns its
// project-trust mode. Unreadable or malformed content yields "off" (fail-closed:
// an attested canonical never covers a dir the live loader would ignore).
func projectTrustGateFor(globalPath string) trustGate {
	data, err := os.ReadFile(globalPath)
	if err != nil {
		return gateOff
	}
	cfg := newConfig()
	if _, ok := parseTier(cfg, string(data), tierScope{}); !ok {
		return gateOff
	}
	return cfg.projectTrust
}

// normalizeForAttest normalizes the tier at abs as the hook would load it: a
// project tier's honored trust lines depend on the global project-trust gate
// and the file's own directory (the fence base).
func normalizeForAttest(content, abs string, global bool) (tierNorm, string, bool) {
	return normalizeTier(content, operatorScope(abs, global))
}

// operatorScope is the scope the hook would load the tier at abs with.
func operatorScope(abs string, global bool) tierScope {
	if global {
		return tierScope{}
	}
	return projectScope(projectTrustGateFor(globalRulesPath()), abs)
}

// attestPath records operator approval of the tier at path (global or project)
// and returns its name and the record's path. `attest` and `edit` share this
// one read → normalize → hash → write code path (`edit --merge` its second
// half, attestNorm), so an edit's attestation is byte-identical to what a
// manual attest would write.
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
	return attestNorm(norm, abs, global)
}

// attestNorm records approval of exactly norm for the tier at abs. It reads
// nothing, so `edit --merge` can attest what it showed rather than the file.
func attestNorm(norm tierNorm, abs string, global bool) (tier, recordPath string, err error) {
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
