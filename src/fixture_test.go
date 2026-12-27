package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"shizo/src/gate"
	"shizo/src/testenv"
)

type fixture struct {
	*testenv.Env
	stdin    string
	out, err string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return &fixture{Env: testenv.New(t)}
}

func (f *fixture) tier(global bool) gate.TierFile {
	f.Helper()
	tier, err := gate.OperatorTier(global)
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

func (f *fixture) loads() {
	f.Helper()
	cfg := gate.LoadPolicy(f.Root, f.Proj)
	if got, _ := gate.Decide("echo", f.Proj, cfg, gate.Environ{Sandboxed: true}); got.Kind != gate.KindAllow {
		f.Fatal(got.Reason)
	}
}

func (f *fixture) record(global bool) gate.AttestRecord {
	f.Helper()
	rec, err := gate.ReadAttestRecord(f.tier(global).RecordPath())
	if err != nil {
		f.Fatal(err)
	}
	return rec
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
