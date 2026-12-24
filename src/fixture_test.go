package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fixture is one install in temporary directories: root holds the rules and
// the records, proj is the project and working directory, bin the whole PATH.
type fixture struct {
	*testing.T
	root, proj, bin string
	env             environ
	stdin           string // of the next run; reading an empty one fails the test
	out, err        string // of the last run
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, root: realTempDir(t), proj: realTempDir(t), bin: realTempDir(t)}
	for k, v := range map[string]string{
		"SHIZO_DIR": f.root, "HOME": realTempDir(t), "PATH": f.bin, "CLAUDE_PROJECT_DIR": f.proj,
		"NONO_CAP_FILE": "", "EDITOR": "", "VISUAL": "",
	} {
		t.Setenv(k, v)
	}
	t.Chdir(f.proj)
	f.env = environ{path: f.bin, tmpdirs: []string{"/tmp"}, sandboxed: true}
	return f
}

func swap[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func (f *fixture) expand(s string) string {
	return strings.NewReplacer("$BIN", f.bin, "$PROJ", f.proj, "$ROOT", f.root, "$HOME", os.Getenv("HOME")).Replace(s)
}

func (f *fixture) exe(names ...string) {
	f.Helper()
	for _, n := range names {
		mkExe(f.T, f.bin, n)
	}
}

func (f *fixture) tier(global bool) tierFile {
	f.Helper()
	tier, err := operatorTier(global)
	if err != nil {
		f.Fatal(err)
	}
	return tier
}

func (f *fixture) write(global bool, rules string) {
	f.Helper()
	writeFile(f.T, "", f.tier(global).abs, f.expand(rules))
}

func (f *fixture) attest(global bool) {
	f.Helper()
	tier := f.tier(global)
	cfg, err := tier.read()
	if err == nil {
		err = tier.attest(cfg)
	}
	if err != nil {
		f.Fatal(err)
	}
}

// install writes and attests the tiers that are not empty.
func (f *fixture) install(global, project string) *fixture {
	f.Helper()
	for i, rules := range []string{global, project} {
		if rules != "" {
			f.write(i == 0, rules)
			f.attest(i == 0)
		}
	}
	return f
}

func (f *fixture) load() *config {
	return loadConfig(globalRulesPath(), projectRulesPathFor(f.proj), f.root)
}

func (f *fixture) loads() *config {
	f.Helper()
	cfg := f.load()
	if cfg.denyAll {
		f.Fatal(cfg.denyReason)
	}
	return cfg
}

func (f *fixture) denies(reason string) {
	f.Helper()
	if cfg := f.load(); !cfg.denyAll || !strings.Contains(cfg.denyReason, reason) {
		f.Errorf("denyAll = %v (%s), want %q", cfg.denyAll, cfg.denyReason, reason)
	}
}

func (f *fixture) decides(want OutcomeKind, commands ...string) {
	f.Helper()
	f.decidesBecause(want, "", commands...)
}

func (f *fixture) decidesBecause(want OutcomeKind, reason string, commands ...string) {
	f.Helper()
	cfg := f.loads()
	for _, c := range commands {
		if got, _ := decide(f.expand(c), f.proj, cfg, f.env); got.Kind != want || !strings.Contains(got.Reason, reason) {
			f.Errorf("%q: got %s (%s), want %s (%s)", c, got.Kind, got.Reason, want, reason)
		}
	}
}

// run checks the exit code and that the output has the given parts.
func (f *fixture) run(rc int, out, err string, args ...string) {
	f.Helper()
	var stdout, stderr bytes.Buffer
	var stdin io.Reader = failingReader{}
	if f.stdin != "" {
		stdin = strings.NewReader(f.stdin)
	}
	got := dispatch(args, stdin, &stdout, &stderr)
	f.out, f.err = stdout.String(), stderr.String()
	if got != rc || !strings.Contains(f.out, f.expand(out)) || !strings.Contains(f.err, f.expand(err)) {
		f.Errorf("shizo %q: rc=%d, want %d\nstdout: %s\nwant: %s\nstderr: %s\nwant: %s", args, got, rc, f.out, out, f.err, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { panic("stdin was read") }

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func chmod(t *testing.T, mode os.FileMode, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(p, 0o755) })
	}
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
