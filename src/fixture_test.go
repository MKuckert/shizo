package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"shizo/src/testenv"
)

type fixture struct {
	*testenv.Env
	env      environ
	stdin    string
	out, err string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{Env: testenv.New(t)}
	f.env = environ{path: f.Bin, tmpdirs: []string{"/tmp"}, sandboxed: true}
	return f
}

func trustGate(gate string) *config {
	cfg := newConfig()
	cfg.projectTrust = gate
	return cfg
}

func (f *fixture) tier(global bool) tierFile {
	f.Helper()
	tier, err := operatorTier(global)
	if err != nil {
		f.Fatal(err)
	}
	return tier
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

func (f *fixture) install(global, project string) *fixture {
	f.Helper()
	for i, rules := range []string{global, project} {
		if rules != "" {
			f.WriteTier(i == 0, rules)
			f.attest(i == 0)
		}
	}
	return f
}

func (f *fixture) load() *config {
	return loadConfig(globalRulesPath(), projectRulesPathFor(f.Proj), f.Root)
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
		if got, _ := decide(f.Expand(c), f.Proj, cfg, f.env); got.Kind != want || !strings.Contains(got.Reason, reason) {
			f.Errorf("%q: got %s (%s), want %s (%s)", c, got.Kind, got.Reason, want, reason)
		}
	}
}

func (f *fixture) run(rc int, out, err string, args ...string) {
	f.Helper()
	var stdout, stderr bytes.Buffer
	var stdin io.Reader = failingReader{}
	if f.stdin != "" {
		stdin = strings.NewReader(f.stdin)
	}
	got := dispatch(args, stdin, &stdout, &stderr)
	f.out, f.err = stdout.String(), stderr.String()
	if got != rc || !strings.Contains(f.out, f.Expand(out)) || !strings.Contains(f.err, f.Expand(err)) {
		f.Errorf("shizo %q: rc=%d, want %d\nstdout: %s\nwant: %s\nstderr: %s\nwant: %s", args, got, rc, f.out, out, f.err, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { panic("stdin was read") }
