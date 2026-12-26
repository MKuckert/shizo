package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func verifyAttestation(global, project *config, projectPath, root string) error {
	if isSandbox() {
		if ok, detail := probeStoreReadOnly(attestDirIn(root)); !ok {
			return errors.New("attestation store is writable in-sandbox: " + detail +
				" — records are forgeable, re-check the sandbox profile")
		}
	}
	if err := verifyTier(global, globalAttestPath(root)); err != nil || project == nil {
		return err
	}
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return fmt.Errorf("project rules path: %w", err)
	}
	return verifyTier(project, projectAttestPath(root, abs))
}

func verifyTier(cfg *config, recordPath string) error {
	rec, err := readAttestRecord(recordPath)
	if err != nil {
		return notAttested(cfg, err)
	}
	return checkRecord(cfg, rec, os.Getenv("PATH"))
}

func notAttested(cfg *config, err error) error {
	command := "shizo attest"
	if !cfg.project {
		command += " --global"
	}
	return fmt.Errorf("%s rules not attested (%w); run `%s`", cfg.tier(), err, command)
}

func probeStoreReadOnly(attestDir string) (ok bool, detail string) {
	entries, err := os.ReadDir(attestDir)
	if err != nil {
		return false, "cannot read attestations/: " + err.Error()
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".attest" {
			continue
		}
		if tryOverwrite(filepath.Join(attestDir, e.Name())) == nil {
			return false, "attestations/ is writable (overwrite succeeded)"
		}
		break
	}
	if tryCreate(filepath.Join(attestDir, fmt.Sprintf(".probe-create-%d", os.Getpid())), 0) == nil {
		return false, "attestations/ is writable (create succeeded)"
	}
	if tryCreate(filepath.Join(filepath.Dir(attestDir), fmt.Sprintf(".probe-parent-%d", os.Getpid())), 0) == nil {
		return false, "attestations/ parent is writable (rename attack possible)"
	}
	return true, "store is read-only"
}

func tryOverwrite(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
	}
	return err
}

func tryCreate(path string, flag int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err == nil {
		f.Close()
		os.Remove(path)
	}
	return err
}

type tierFile struct {
	path   string
	abs    string
	global bool
}

func newTierFile(path string, global bool) (tierFile, error) {
	abs, err := filepath.Abs(path)
	return tierFile{path, abs, global}, err
}

func operatorTier(global bool) (tierFile, error) {
	if global {
		return newTierFile(globalRulesPath(), true)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return tierFile{}, err
	}
	return newTierFile(projectRulesPathFor(cwd), false)
}

func (t tierFile) recordPath() string {
	if t.global {
		return globalAttestPath(operatorRoot())
	}
	return projectAttestPath(operatorRoot(), t.abs)
}

func (t tierFile) scope() tierScope {
	if t.global {
		return tierScope{}
	}
	return projectScope(installedGlobal(), t.abs)
}

func (t tierFile) read() (*config, error) {
	data, err := os.ReadFile(t.path)
	if err != nil {
		return nil, fmt.Errorf("unreadable: %s: %w", t.path, err)
	}
	return parseTier(string(data), t.scope())
}

func installedGlobal() *config {
	data, _ := os.ReadFile(globalRulesPath())
	if cfg, _ := parseTier(string(data), tierScope{}); cfg != nil {
		return cfg
	}
	return newConfig()
}

func (t tierFile) attest(cfg *config) error {
	fields := map[string]string{
		"schema":       attestSchema,
		"tier":         cfg.tier(),
		"norm-version": normVersion,
		"rules-path":   t.abs,
		"rules-hash":   hashCanonical(cfg.canonical()),
		"attested-at":  time.Now().UTC().Format(time.RFC3339),
		"attested-by":  attestedBy(),
	}
	if t.global {
		fields["normalized-path"] = normalizedPath(os.Getenv("PATH"), cfg.trusted)
	}
	return writeAttestRecord(t.recordPath(), attestRecord{fields, cfg.canonical()})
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

var attestFieldOrder = []string{
	"schema", "tier", "norm-version", "rules-path", "rules-hash",
	"attested-at", "attested-by", "normalized-path",
}

func writeAttestRecord(path string, rec attestRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var lines []string
	for _, k := range attestFieldOrder {
		if v, ok := rec.fields[k]; ok {
			lines = append(lines, k+" "+v)
		}
	}
	lines = append(append(lines, "rules"), rec.rules...)
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func readAttestRecord(path string) (attestRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return attestRecord{}, err
	}
	return parseAttestRecord(string(data)), nil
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
