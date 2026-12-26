package gate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func verifyAttestation(global, project *Config, projectPath, root string) error {
	if InSandbox() {
		if ok, detail := ProbeStoreReadOnly(AttestDirIn(root)); !ok {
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

func verifyTier(cfg *Config, recordPath string) error {
	rec, err := ReadAttestRecord(recordPath)
	if err != nil {
		return notAttested(cfg, err)
	}
	return CheckRecord(cfg, rec, os.Getenv("PATH"))
}

func notAttested(cfg *Config, err error) error {
	command := "shizo attest"
	if !cfg.project {
		command += " --global"
	}
	return fmt.Errorf("%s rules not attested (%w); run `%s`", cfg.Tier(), err, command)
}

func ProbeStoreReadOnly(attestDir string) (ok bool, detail string) {
	entries, err := os.ReadDir(attestDir)
	if err != nil {
		return false, "cannot read attestations/: " + err.Error()
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".attest" {
			continue
		}
		if TryOverwrite(filepath.Join(attestDir, e.Name())) == nil {
			return false, "attestations/ is writable (overwrite succeeded)"
		}
		break
	}
	if TryCreate(filepath.Join(attestDir, fmt.Sprintf(".probe-create-%d", os.Getpid())), 0) == nil {
		return false, "attestations/ is writable (create succeeded)"
	}
	if TryCreate(filepath.Join(filepath.Dir(attestDir), fmt.Sprintf(".probe-parent-%d", os.Getpid())), 0) == nil {
		return false, "attestations/ parent is writable (rename attack possible)"
	}
	return true, "store is read-only"
}

func TryOverwrite(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
	}
	return err
}

func TryCreate(path string, flag int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err == nil {
		f.Close()
		os.Remove(path)
	}
	return err
}

type TierFile struct {
	Path   string
	Abs    string
	Global bool
}

func NewTierFile(path string, global bool) (TierFile, error) {
	abs, err := filepath.Abs(path)
	return TierFile{path, abs, global}, err
}

func OperatorTier(global bool) (TierFile, error) {
	if global {
		return NewTierFile(GlobalRulesPath(), true)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return TierFile{}, err
	}
	return NewTierFile(ProjectRulesPathFor(cwd), false)
}

func (t TierFile) RecordPath() string {
	if t.Global {
		return globalAttestPath(OperatorRoot())
	}
	return projectAttestPath(OperatorRoot(), t.Abs)
}

func (t TierFile) Scope() TierScope {
	if t.Global {
		return TierScope{}
	}
	return ProjectScope(InstalledGlobal(), t.Abs)
}

func (t TierFile) Read() (*Config, error) {
	data, err := os.ReadFile(t.Path)
	if err != nil {
		return nil, fmt.Errorf("unreadable: %s: %w", t.Path, err)
	}
	return ParseTier(string(data), t.Scope())
}

func InstalledGlobal() *Config {
	data, _ := os.ReadFile(GlobalRulesPath())
	if cfg, _ := ParseTier(string(data), TierScope{}); cfg != nil {
		return cfg
	}
	return NewConfig()
}

func (t TierFile) Attest(cfg *Config) error {
	fields := map[string]string{
		"schema":       attestSchema,
		"tier":         cfg.Tier(),
		"norm-version": NormVersion,
		"rules-path":   t.Abs,
		"rules-hash":   hashCanonical(cfg.Canonical()),
		"attested-at":  time.Now().UTC().Format(time.RFC3339),
		"attested-by":  attestedBy(),
	}
	if t.Global {
		fields["normalized-path"] = NormalizedPath(os.Getenv("PATH"), cfg.Trusted)
	}
	return writeAttestRecord(t.RecordPath(), AttestRecord{fields, cfg.Canonical()})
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

func writeAttestRecord(path string, rec AttestRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var lines []string
	for _, k := range attestFieldOrder {
		if v, ok := rec.Fields[k]; ok {
			lines = append(lines, k+" "+v)
		}
	}
	lines = append(append(lines, "rules"), rec.Rules...)
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func ReadAttestRecord(path string) (AttestRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return AttestRecord{}, err
	}
	return parseAttestRecord(string(data)), nil
}

func ReadGlobalAttestation() (*Config, AttestRecord, error) {
	data, err := os.ReadFile(GlobalRulesPath())
	if err != nil {
		return nil, AttestRecord{}, fmt.Errorf("global rules unreadable: %w", err)
	}
	cfg, err := ParseTier(string(data), TierScope{})
	if err != nil {
		return nil, AttestRecord{}, fmt.Errorf("global rules failed to normalize for attestation: %w", err)
	}
	rec, err := ReadAttestRecord(globalAttestPath(OperatorRoot()))
	if err != nil {
		return nil, AttestRecord{}, notAttested(cfg, err)
	}
	return cfg, rec, nil
}
