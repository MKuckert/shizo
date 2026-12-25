package main

import (
	"strings"
	"testing"
)

func TestRunAttest(t *testing.T) {
	const gated = "project-trust under-cwd\nsandbox nono\n"
	f := newFixture(t)
	f.write(true, "sandbox nono\ntrust $BIN\nallow git status ANY\n")
	f.run(0, "", "", "attest", "--global")
	f.loads()

	f.write(false, "deny git push ANY\n")
	f.run(0, "", "", "attest", f.tier(false).abs)
	f.loads()
	f.run(0, "attested project tier", "", "attest", "")
	f.run(0, "attested global tier", "", "attest", "--global", "")

	f.install(gated, "")
	f.write(false, "trust node_modules/.bin\n")
	for _, file := range []string{f.tier(false).abs, ".shizo"} {
		f.run(0, "", "", "attest", file)
		if want := `trust "` + f.proj + `/node_modules/.bin"`; f.record(false).rules[0] != want {
			t.Errorf("%s: record %q should hold the honored trust line %q", file, f.record(false).rules, want)
		}
		f.loads()
	}

	f.write(true, "sandbox nono\n")
	f.run(0, "", "", "attest", ".shizo")
	if got := strings.Join(f.record(false).rules, "\n"); strings.Contains(got, "trust ") {
		t.Errorf("gate off: record must not hold the trust line: %s", got)
	}

	f.write(true, "wat is this\n")
	f.run(1, "", "unknown directive", "attest", "--global")
	f.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	f.run(1, "", "must be run outside the sandbox", "attest", "--global")
}
