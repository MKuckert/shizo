package main

import (
	"os"
	"strings"
	"testing"

	"shizo/src/gate"
)

func TestRunAttest(t *testing.T) {
	const gated = "project-trust under-cwd\nsandbox nono\n"
	f := newFixture(t)
	f.WriteTier(true, "sandbox nono\ntrust $BIN\nallow git status ANY\n")
	f.run(0, "", "", "attest", "--global")
	f.loads()

	f.WriteTier(false, "deny git push ANY\n")
	f.run(0, "", "", "attest", f.tier(false).Abs)
	f.loads()
	f.run(0, "attested project tier", "", "attest", "")
	f.run(0, "attested global tier", "", "attest", "--global", "")

	f.install(gated, "")
	f.WriteTier(false, "trust node_modules/.bin\n")
	for _, file := range []string{f.tier(false).Abs, ".shizo"} {
		f.run(0, "", "", "attest", file)
		if want := `trust "` + f.Proj + `/node_modules/.bin"`; f.record(false).Rules[0] != want {
			t.Errorf("%s: record %q should hold the honored trust line %q", file, f.record(false).Rules, want)
		}
		f.loads()
	}

	f.WriteTier(true, "sandbox nono\n")
	f.run(0, "", "", "attest", ".shizo")
	if got := strings.Join(f.record(false).Rules, "\n"); strings.Contains(got, "trust ") {
		t.Errorf("gate off: record must not hold the trust line: %s", got)
	}

	f.WriteTier(true, "wat is this\n")
	f.run(1, "", "unknown directive", "attest", "--global")
	f.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	f.run(1, "", "must be run outside the sandbox", "attest", "--global")
}

func TestCommandsShowOverrides(t *testing.T) {
	const line = "overrides global: deny npm ANY\n"
	f := newFixture(t).install("sandbox nono\ntrust $BIN\n"+"deny npm ANY reason \"ask first\"\ndeny git push ANY\n", "")
	f.Exe("npm")
	f.WriteTier(false, "# tests\nallow npm test\nallow npm run ANY\n")
	f.run(0, line, "", "attest")
	if strings.Count(f.out, "overrides global") != 1 {
		t.Errorf("want one line per override:\n%s", f.out)
	}
	f.run(0, "$PROJ/.shizo:2: note: "+line+"0 error(s), 0 warning(s)\n", "", "validate")
	f.run(0, ".shizo:2: note: "+line, "", "validate", "--project", ".shizo")
	f.run(0, "attested global tier", "", "attest", "--global")
	if strings.Contains(f.out, "overrides") {
		t.Errorf("the global tier overrides nothing:\n%s", f.out)
	}
	f.run(0, "decision: allow", "", "test", "--assume-sandboxed", "npm test")

	f.WriteTier(false, "allow git push origin\n")
	f.run(1, "- overrides deny \"npm\" ANY\n", "", "attest", "--diff")
	f.run(1, "+ overrides deny \"git\" \"push\" ANY\n", "", "attest", "--diff")
	os.Remove(gate.GlobalRulesPath())
	f.run(0, "0 error(s), 0 warning(s)", "", "validate", "--project", ".shizo")
}
