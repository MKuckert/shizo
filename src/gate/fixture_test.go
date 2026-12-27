package gate

import (
	"strings"
	"testing"

	"shizo/src/testenv"
)

type fixture struct {
	*testenv.Env
	env Environ
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{Env: testenv.New(t)}
	f.env = Environ{path: f.Bin, tmpdirs: []string{"/tmp"}, Sandboxed: true}
	return f
}

func trustGate(gate string) *Config {
	cfg := NewConfig()
	cfg.projectTrust = gate
	return cfg
}

func (f *fixture) tier(global bool) TierFile {
	f.Helper()
	tier, err := OperatorTier(global)
	if err != nil {
		f.Fatal(err)
	}
	return tier
}

func (f *fixture) attest(global bool) {
	f.Helper()
	tier := f.tier(global)
	cfg, err := tier.Read()
	if err == nil {
		err = tier.Attest(cfg)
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

func (f *fixture) load() *Config {
	return LoadPolicy(f.Root, f.Proj)
}

func (f *fixture) loads() *Config {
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
		if got, _ := Decide(f.Expand(c), f.Proj, cfg, f.env); got.Kind != want || got.Reason == "" || !strings.Contains(got.Reason, reason) {
			f.Errorf("%q: got %s (%s), want %s (%s)", c, got.Kind, got.Reason, want, reason)
		}
	}
}
