package main

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestDiffLines(t *testing.T) {
	cases := []struct {
		name     string
		old, new []string
		want     []string
	}{
		{"identical", []string{"a", "b"}, []string{"a", "b"}, nil},
		{"removed and added", []string{"a", "b", "c"}, []string{"a", "c", "d"}, []string{"- b", "+ d"}},
		{"replaced in place", []string{"a", "b", "c"}, []string{"a", "x", "c"}, []string{"- b", "+ x"}},
		{"from empty", nil, []string{"a", "b"}, []string{"+ a", "+ b"}},
		{"to empty", []string{"a"}, nil, []string{"- a"}},
		{"duplicate line dropped", []string{"a", "a"}, []string{"a"}, []string{"- a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := diffLines(c.old, c.new)
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// An agent controls the current tier's size, so memory must stay linear: a
// 4000×4000 table alone would be 128 MB.
func TestDiffLinesLinearMemory(t *testing.T) {
	var attested, current []string
	for i := range 4000 {
		line := fmt.Sprintf("allow %q", fmt.Sprint(i))
		attested = append(attested, line)
		if i%100 == 0 {
			line += " ANY" // 40 changed lines
		}
		current = append(current, line)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := diffLines(attested, current)
	runtime.ReadMemStats(&after)
	if len(got) != 80 {
		t.Errorf("got %d diff lines, want 80", len(got))
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 16<<20 {
		t.Errorf("diffLines allocated %d bytes for 4000 lines; want linear memory", alloc)
	}
}

// The diff must be minimal: removals and additions are exactly the lines
// outside a longest common subsequence, and each side keeps its order.
func TestDiffLinesMinimal(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	gen := func() []string {
		s := make([]string, rng.IntN(12))
		for i := range s {
			s[i] = string(rune('a' + rng.IntN(4)))
		}
		return s
	}
	for range 2000 {
		a, b := gen(), gen()
		var removed, added []string
		for _, l := range diffLines(a, b) {
			if rest, ok := strings.CutPrefix(l, "- "); ok {
				removed = append(removed, rest)
			} else {
				added = append(added, strings.TrimPrefix(l, "+ "))
			}
		}
		lcs := lcsLen(a, b)
		if len(removed) != len(a)-lcs || len(added) != len(b)-lcs {
			t.Fatalf("a=%q b=%q: -%d +%d, want -%d +%d", a, b, len(removed), len(added), len(a)-lcs, len(b)-lcs)
		}
		if !isSubsequence(removed, a) || !isSubsequence(added, b) {
			t.Fatalf("a=%q b=%q: removed %q / added %q out of order", a, b, removed, added)
		}
	}
}

// lcsLen is a textbook quadratic reference, fine for tiny test inputs.
func lcsLen(a, b []string) int {
	prev := make([]int, len(b)+1)
	for i := range a {
		cur := make([]int, len(b)+1)
		for j := range b {
			if a[i] == b[j] {
				cur[j+1] = prev[j] + 1
			} else {
				cur[j+1] = max(prev[j+1], cur[j])
			}
		}
		prev = cur
	}
	return prev[len(b)]
}

func isSubsequence(sub, s []string) bool {
	i := 0
	for _, x := range s {
		if i < len(sub) && sub[i] == x {
			i++
		}
	}
	return i == len(sub)
}

func TestPrintDiffLinesColor(t *testing.T) {
	lines := []string{"- allow \"a\"", "+ allow \"b\""}
	var on, off bytes.Buffer
	printDiffLines(&on, colorer{enabled: true}, lines)
	printDiffLines(&off, colorer{}, lines)
	if want := "\033[31m- allow \"a\"\033[0m\n\033[32m+ allow \"b\"\033[0m\n"; on.String() != want {
		t.Errorf("colored: got %q, want %q", on.String(), want)
	}
	if want := "- allow \"a\"\n+ allow \"b\"\n"; off.String() != want {
		t.Errorf("plain: got %q, want %q", off.String(), want)
	}
}

// attestGlobalTier writes and attests a global tier trusting bin, with PATH=bin.
func attestGlobalTier(t *testing.T, root, bin string) {
	t.Helper()
	t.Setenv("PATH", bin)
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)
}

func TestRunAttestDiffProject(t *testing.T) {
	root := t.TempDir()
	attestGlobalTier(t, root, t.TempDir())
	projDir := t.TempDir()
	body := "deny git push ANY\nallow git status ANY\n"
	proj := writeFile(t, projDir, ".shizo", body)
	attestProject(t, root, proj, body, "off")

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 0 {
		t.Fatalf("unchanged tier: rc=%d out=%s err=%s", rc, out.String(), errb.String())
	}

	writeFile(t, projDir, ".shizo", "deny git push ANY\nallow rm ANY\n")
	out.Reset()
	errb.Reset()
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("changed tier: rc=%d, want 1; err=%s", rc, errb.String())
	}
	want := "- allow \"git\" \"status\" ANY\n+ allow \"rm\" ANY\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("diff output:\n%s\nwant suffix:\n%s", out.String(), want)
	}
}

// The hook checks the global PATH snapshot before trusting a project tier, so
// a project diff shows that drift and fails on it too.
func TestRunAttestDiffProjectPathDrift(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	attestGlobalTier(t, root, bin)
	body := "deny git push ANY\n"
	proj := writeFile(t, t.TempDir(), ".shizo", body)
	attestProject(t, root, proj, body, "off")

	t.Setenv("PATH", "")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("PATH drift: rc=%d, want 1; err=%s", rc, errb.String())
	}
	if want := "- PATH " + bin + "\n+ PATH \n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("diff output:\n%s\nwant suffix:\n%s", out.String(), want)
	}
}

// Without an attested global tier the hook denies every project tier.
func TestRunAttestDiffProjectUnattestedGlobal(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "deny git push ANY\n"
	proj := writeFile(t, t.TempDir(), ".shizo", body)
	attestProject(t, root, proj, body, "off")

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("unattested global: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "global") {
		t.Errorf("missing global-tier reason: %q", errb.String())
	}
}

// An added project trust line fails --diff and shows up under the same gate the
// hook applies. The path is agent-written, so control characters arrive quoted
// and cannot hide the line on the operator's terminal.
func TestRunAttestDiffProjectTrust(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	global := "sandbox nono\nproject-trust under-cwd\n"
	writeFile(t, root, "global/rules", global)
	attestGlobal(t, root, global)
	projDir := t.TempDir()
	body := "deny git push ANY\n"
	proj := writeFile(t, projDir, ".shizo", body)
	attestProject(t, root, proj, body, "under-cwd")

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 0 {
		t.Fatalf("unchanged tier: rc=%d out=%s err=%s", rc, out.String(), errb.String())
	}

	for _, dir := range []string{"node_modules/.bin", "bin\r\x1b[2K"} {
		writeFile(t, projDir, ".shizo", body+"trust '"+dir+"'\n")
		out.Reset()
		errb.Reset()
		if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
			t.Fatalf("%q: rc=%d, want 1; err=%s", dir, rc, errb.String())
		}
		if want := "+ trust " + strconv.Quote(filepath.Join(projDir, dir)) + "\n"; !strings.Contains(out.String(), want) {
			t.Errorf("%q: diff output:\n%q\nwant line:\n%q", dir, out.String(), want)
		}
	}
}

func TestRunAttestDiffMissingRecord(t *testing.T) {
	t.Setenv("SHIZO_DIR", t.TempDir())
	proj := writeFile(t, t.TempDir(), ".shizo", "deny git push ANY\n")
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("unattested tier: rc=%d, want 1", rc)
	}
	if !strings.Contains(out.String(), "no attestation record") ||
		!strings.HasSuffix(out.String(), "+ deny \"git\" \"push\" ANY\n") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}

// Runs in-sandbox (it only reads) and reports trusted-PATH drift like loadConfig.
func TestRunAttestDiffGlobalPathDrift(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	body := "sandbox nono\ntrust " + bin + "\nallow git status ANY\n"
	writeFile(t, root, "global/rules", body)
	attestGlobal(t, root, body)
	t.Setenv("NONO_CAP_FILE", "/tmp/fake-cap")

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", "--global"}, &out, &errb); rc != 0 {
		t.Fatalf("freshly attested: rc=%d out=%s err=%s", rc, out.String(), errb.String())
	}

	t.Setenv("PATH", "")
	out.Reset()
	errb.Reset()
	if rc := runAttest([]string{"--diff", "--global"}, &out, &errb); rc != 1 {
		t.Fatalf("PATH drift: rc=%d, want 1", rc)
	}
	if want := "- PATH " + bin + "\n+ PATH \n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("diff output:\n%s\nwant suffix:\n%s", out.String(), want)
	}
}

// The verdict trusts the hash, not the advisory block: an edited block must
// not hide a rule change, and is flagged.
func TestRunAttestDiffTamperedRecordBlock(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	projDir := t.TempDir()
	body := "deny git push ANY\n"
	proj := writeFile(t, projDir, ".shizo", body)
	attestProject(t, root, proj, body, "off")
	changed := "deny git push ANY\nallow rm ANY\n"
	writeFile(t, projDir, ".shizo", changed)
	// Rewrite the advisory block to the changed rules, keeping the old hash.
	abs, _ := filepath.Abs(proj)
	rec, _ := readAttestRecord(projectAttestPath(root, abs))
	norm, _, _ := normalizeTier(changed, tierScope{true, "off", projDir})
	if err := writeAttestRecord(projectAttestPath(root, abs), rec, norm.canonical); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("hash mismatch hidden by edited block: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "does not match its hash") {
		t.Errorf("missing tamper warning: %q", errb.String())
	}
}

// A record from an older normalization fails the check and says the diff may
// be format-only, rather than presenting every line as a rule change.
func TestRunAttestDiffStaleNormVersion(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIZO_DIR", root)
	body := "deny git push ANY\n"
	proj := writeFile(t, t.TempDir(), ".shizo", body)
	attestProject(t, root, proj, body, "off")
	abs, _ := filepath.Abs(proj)
	rec, _ := readAttestRecord(projectAttestPath(root, abs))
	rec["norm-version"] = "1"
	if err := writeAttestRecord(projectAttestPath(root, abs), rec, "deny git push ANY"); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", proj}, &out, &errb); rc != 1 {
		t.Fatalf("stale norm-version: rc=%d, want 1", rc)
	}
	if !strings.Contains(errb.String(), "may differ only in format") {
		t.Errorf("missing format-only warning: %q", errb.String())
	}
}

func TestRunAttestDiffErrors(t *testing.T) {
	t.Setenv("SHIZO_DIR", t.TempDir())
	var out, errb bytes.Buffer
	if rc := runAttest([]string{"--diff", filepath.Join(t.TempDir(), "missing")}, &out, &errb); rc != 2 {
		t.Errorf("unreadable FILE: rc=%d, want 2", rc)
	}
	bad := writeFile(t, t.TempDir(), ".shizo", "wat is this\n")
	if rc := runAttest([]string{"--diff", bad}, &out, &errb); rc != 2 {
		t.Errorf("malformed FILE: rc=%d, want 2", rc)
	}
}

func TestEscapeHidden(t *testing.T) {
	for in, want := range map[string]string{
		`deny "é — \\n" ANY`:   `deny "é — \\n" ANY`,
		"a\tb\r\x00\x1b[2K":    `a\tb\r\x00\x1b[2K`,
		"a\u202e\u200b\u00a0b": `a\u202e\u200b\u00a0b`,
		"a\u034f\u3164\ufe0f":  `a\u034f\u3164\ufe0f`, // IsPrint accepts these
		"a\xffb\ufffd":         "a\\xffb\ufffd",
	} {
		if got := escapeHidden(in); got != want {
			t.Errorf("escapeHidden(%q) = %q, want %q", in, got, want)
		}
	}
}
