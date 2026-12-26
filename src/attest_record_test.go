package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"shizo/src/testenv"
)

func (f *fixture) record(global bool) attestRecord {
	f.Helper()
	rec, err := readAttestRecord(f.tier(global).recordPath())
	if err != nil {
		f.Fatal(err)
	}
	return rec
}

func TestAttestRecordRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.attest")
	fields := map[string]string{
		"schema": attestSchema, "tier": "global", "norm-version": normVersion,
		"rules-path": "/repo/.shizo", "rules-hash": "sha256:deadbeef",
		"attested-at": "2026-09-09T12:34:56Z", "attested-by": "me@host",
		"normalized-path": "/usr/bin:/bin",
	}
	if err := writeAttestRecord(path, attestRecord{fields, []string{"allow git status ANY"}}); err != nil {
		t.Fatal(err)
	}
	got, err := readAttestRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if got.fields[k] != v {
			t.Errorf("field %q: got %q, want %q", k, got.fields[k], v)
		}
	}
	if data := testenv.ReadFile(t, path); !strings.Contains(data, "\nrules\nallow git status ANY\n") {
		t.Errorf("advisory rules block missing from record:\n%s", data)
	}
}

func TestLoadConfigNeedsAttestation(t *testing.T) {
	const global = "project-trust under-cwd\nsandbox nono\ntrust $BIN\nallow git status ANY\ndeny git push ANY reason \"ask first\"\n"
	const project = "deny git push ANY\nask rm ANY reason \"check the path\"\n"
	const globalChanged, projectChanged = "global rules changed", "project rules changed"
	for _, c := range []struct {
		name   string
		change func(f *fixture)
		want   string
	}{
		{"attested", func(f *fixture) {}, ""},
		{"global not attested", func(f *fixture) { os.Remove(f.tier(true).recordPath()) }, "run `shizo attest --global`"},
		{"project not attested", func(f *fixture) { os.Remove(f.tier(false).recordPath()) }, "run `shizo attest`"},
		{"no project tier", func(f *fixture) { os.Remove(f.tier(false).path) }, ""},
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
		{"norm-version", func(f *fixture) { f.TamperRecord(f.tier(true).recordPath(), "norm-version", "999") }, "mismatch — re-attest"},
		{"schema", func(f *fixture) { f.TamperRecord(f.tier(false).recordPath(), "schema", "999") }, "mismatch — re-attest"},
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
		if ok, got := probeStoreReadOnly(dir); ok != want || !strings.Contains(got, detail) {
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
		if ok, _ := probeStoreReadOnly(filepath.Join(root, "attestations")); ok {
			t.Errorf("%s: a writable store must not pass", name)
		}
	}
	if got := testenv.ReadFile(t, victim); got != "keep" {
		t.Errorf("a probe changed the linked file to %q", got)
	}
}
