package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func (f *fixture) record(global bool) AttestRecord {
	f.Helper()
	rec, err := readAttestRecord(f.tier(global).RecordPath())
	if err != nil {
		f.Fatal(err)
	}
	return rec
}

func TestAttestRecordRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.attest")
	fields := map[string]string{
		"schema": attestSchema, "tier": "global", "norm-version": NormVersion,
		"rules-path": "/repo/.shizo", "rules-hash": "sha256:deadbeef",
		"attested-at": "2026-09-09T12:34:56Z", "attested-by": "me@host",
		"normalized-path": "/usr/bin:/bin",
	}
	if err := writeAttestRecord(path, AttestRecord{fields, []string{"allow git status ANY"}}); err != nil {
		t.Fatal(err)
	}
	got, err := readAttestRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if got.Fields[k] != v {
			t.Errorf("field %q: got %q, want %q", k, got.Fields[k], v)
		}
	}
	if !slices.Equal(got.Rules, []string{"allow git status ANY"}) {
		t.Errorf("rules = %q", got.Rules)
	}
	if data := testenv.ReadFile(t, path); !strings.Contains(data, "\nrules\nallow git status ANY\n") {
		t.Errorf("advisory rules block missing from record:\n%s", data)
	}
}

func TestLoadPolicyNeedsAttestation(t *testing.T) {
	const global = "project-trust under-cwd\nsandbox nono\ntrust $BIN\nallow git status ANY\ndeny git push ANY reason \"ask first\"\n"
	const project = "deny git push ANY\nask rm ANY reason \"check the path\"\n"
	const globalChanged, projectChanged = "global rules changed", "project rules changed"
	for _, c := range []struct {
		name   string
		change func(f *fixture)
		want   string
	}{
		{"attested", func(f *fixture) {}, ""},
		{"global not attested", func(f *fixture) { os.Remove(f.tier(true).RecordPath()) }, "run `shizo attest --global`"},
		{"project not attested", func(f *fixture) { os.Remove(f.tier(false).RecordPath()) }, "run `shizo attest`"},
		{"no project tier", func(f *fixture) { os.Remove(f.tier(false).Path) }, ""},
		{"global rule added", func(f *fixture) { f.WriteTier(true, global+"allow git push ANY\n") }, globalChanged},
		{"global reason changed", func(f *fixture) { f.WriteTier(true, strings.Replace(global, "ask first", "just do it", 1)) }, globalChanged},
		{"global reason dropped", func(f *fixture) { f.WriteTier(true, strings.Replace(global, ` reason "ask first"`, "", 1)) }, globalChanged},
		{"project rule added", func(f *fixture) { f.WriteTier(false, project+"allow rm ANY\n") }, projectChanged},
		{"project reason changed", func(f *fixture) { f.WriteTier(false, strings.Replace(project, "check", "ignore", 1)) }, projectChanged},
		{"project trust added", func(f *fixture) { f.WriteTier(false, project+"trust node_modules/.bin\n") }, projectChanged},
		{"default deny added", func(f *fixture) { f.WriteTier(false, "default deny\n"+project) }, projectChanged},
		{"default deny removed", func(f *fixture) {
			f.install("", "default deny\n"+project)
			f.loads()
			f.WriteTier(false, project)
		}, projectChanged},
		{"ignored project trust added", func(f *fixture) { f.WriteTier(false, project+"trust /tmp/evil\n") }, ""},
		{"norm-version", func(f *fixture) { f.TamperRecord(f.tier(true).RecordPath(), "norm-version", "999") }, "mismatch — re-attest"},
		{"schema", func(f *fixture) { f.TamperRecord(f.tier(false).RecordPath(), "schema", "999") }, "mismatch — re-attest"},
		{"PATH drift", func(f *fixture) { f.Setenv("PATH", "/nowhere") }, "PATH (trust-dir subset) changed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).install(global, project)
			c.change(f)
			if c.want == "" {
				f.loads()
			} else {
				f.denies(c.want)
			}
		})
	}
}

func TestUnapprovedProjectIsDeniedBeforeOverrides(t *testing.T) {
	const global = "sandbox nono\ndeny npm ANY\n"
	const project = "allow npm test\nallow npm run ANY\n"
	for _, c := range []struct {
		name, project string
		change        func(f *fixture, record string)
		want          string
		overrides     int
	}{
		{"attested", project, func(*fixture, string) {}, "", 1},
		{"without rules", "# none\n", func(*fixture, string) {}, "", 0},
		{"never attested", project, func(_ *fixture, record string) { os.Remove(record) }, "project rules not attested", 0},
		{"outdated record", project, func(f *fixture, record string) { f.TamperRecord(record, "schema", "999") }, "project attestation schema/norm-version mismatch", 0},
		{"rule added", project, func(f *fixture, _ string) { f.WriteTier(false, project+"allow npm ci\n") }, "project rules changed since attestation", 0},
		{"new global rule is overridden", project, func(f *fixture, _ string) { f.WriteTier(true, global+"ask npm run ANY\n") }, "project rules changed since attestation", 2},
		{"global rule no longer overridden", project, func(f *fixture, _ string) { f.WriteTier(true, "sandbox nono\n") }, "project rules changed since attestation", 0},
		{"rules in the record altered", project, func(f *fixture, record string) { f.TamperRecord(record, "rules", "x") }, "", 1},
	} {
		f := newFixture(t).install(global, c.project)
		record := f.tier(false).RecordPath()
		c.change(f, record)
		installed, err := f.tier(true).Read()
		if err != nil {
			t.Fatal(err)
		}
		tier, err := parseTierWithoutOverrides(testenv.ReadFile(t, f.tier(false).Path), ProjectScope(installed, f.tier(false).Path))
		if err != nil {
			t.Fatal(err)
		}
		err = verifyThenFindOverrides(installed, tier, record)
		if (err == nil) != (c.want == "") || err != nil && !strings.HasPrefix(err.Error(), c.want) || len(tier.overrides) != c.overrides {
			t.Errorf("%s: %v with %d overrides, want %q with %d", c.name, err, len(tier.overrides), c.want, c.overrides)
		}
	}
}

func TestDangerouslyNoneSkipsAttestation(t *testing.T) {
	f := newFixture(t)
	f.WriteTier(true, "sandbox dangerously-none\nallow git status ANY\n")
	f.loads()
}

func TestProbeStoreReadOnly(t *testing.T) {
	testenv.NeedsNonRoot(t)
	store := func(record bool) string {
		dir := filepath.Join(t.TempDir(), "attestations")
		if record {
			testenv.WriteFile(t, dir, "global.attest", "schema 1\n")
		} else if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := func(dir string, want bool, detail string) {
		t.Helper()
		if ok, got := ProbeStoreReadOnly(dir); ok != want || !strings.Contains(got, detail) {
			t.Errorf("got %v (%s), want %v (%s)", ok, got, want, detail)
		}
	}
	check(filepath.Join(t.TempDir(), "nope"), false, "cannot read")
	check(store(true), false, "overwrite succeeded")
	mixed := store(true)
	testenv.Chmod(t, 0o444, testenv.WriteFile(t, mixed, ".note", ""))
	check(mixed, false, "overwrite succeeded")
	empty := store(false)
	check(empty, false, "create succeeded")
	testenv.Chmod(t, 0o555, empty)
	check(empty, false, "parent is writable")
	locked := store(true)
	testenv.Chmod(t, 0o444, filepath.Join(locked, "global.attest"))
	check(locked, false, "create succeeded")
	testenv.Chmod(t, 0o555, locked, filepath.Dir(locked))
	check(locked, true, "")
}

func TestProbeStoreSparesLinkedFile(t *testing.T) {
	victim := testenv.WriteFile(t, t.TempDir(), "victim", "keep")
	for _, name := range []string{"attestations/.probe-create", ".probe-parent"} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "attestations"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(root, fmt.Sprintf("%s-%d", name, os.Getpid()))); err != nil {
			t.Fatal(err)
		}
		if ok, _ := ProbeStoreReadOnly(filepath.Join(root, "attestations")); ok {
			t.Errorf("%s: a writable store must not pass", name)
		}
	}
	if got := testenv.ReadFile(t, victim); got != "keep" {
		t.Errorf("a probe changed the linked file to %q", got)
	}
}

func TestLoadPolicyInSandboxNeedsReadOnlyStore(t *testing.T) {
	testenv.NeedsNonRoot(t)
	f := newFixture(t).install("sandbox nono\n", "")
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")
	f.denies("attestation store is writable in-sandbox: attestations/ is writable (overwrite succeeded)")
	testenv.Chmod(t, 0o444, f.tier(true).RecordPath())
	testenv.Chmod(t, 0o555, AttestDirIn(f.Root), f.Root)
	f.loads()
}

func TestCheckInstalledGlobal(t *testing.T) {
	const nono = "sandbox nono\nallow ls\n"
	for _, c := range []struct {
		name, attested, installed string
		euid                      int
		want                      string
	}{
		{"attested", nono, "", 1000, ""},
		{"root", nono, "", 0, "sandbox nono requires a non-root user"},
		{"changed", nono, nono + "allow cat\n", 1000, "global rules changed since attestation"},
		{"never attested", "", nono, 1000, "global rules not attested"},
		{"missing", "", "", 1000, "global rules unreadable"},
		{"malformed", nono, "bogus\n", 1000, "global rules failed to normalize"},
		{"no sandbox", "", "sandbox dangerously-none\n", 0, ""},
	} {
		f := newFixture(t).install(c.attested, "")
		if c.installed != "" {
			f.WriteTier(true, c.installed)
		}
		testenv.Swap(t, &euid, func() int { return c.euid })
		err := CheckInstalledGlobal()
		if (err == nil) != (c.want == "") || err != nil && !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestReadGlobalAttestation(t *testing.T) {
	f := newFixture(t)
	fails := func(want string) {
		t.Helper()
		if _, _, err := ReadGlobalAttestation(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	fails("global rules unreadable")
	f.WriteTier(true, "wat is this\n")
	fails("global rules failed to normalize")
	f.WriteTier(true, "sandbox nono\nallow git status\n")
	fails("run `shizo attest --global`")
	f.attest(true)
	tier, rec, err := ReadGlobalAttestation()
	if err != nil || len(tier.Rules[VerbAllow]) != 1 || !rec.Intact() {
		t.Fatalf("got %+v, %+v, %v", tier, rec, err)
	}
	f.TamperRecord(f.tier(true).RecordPath(), "rules", `allow "rm" ANY`)
	if _, rec, _ := ReadGlobalAttestation(); rec.Intact() {
		t.Error("a record with other rules must not be intact")
	}
}

func TestReadMissingTier(t *testing.T) {
	if _, err := newFixture(t).tier(false).Read(); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("got %v", err)
	}
}
