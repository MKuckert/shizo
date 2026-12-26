package main

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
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

func TestDiffLinesLinearMemory(t *testing.T) {
	var attested, current []string
	for i := range 4000 {
		line := fmt.Sprintf("allow %q", fmt.Sprint(i))
		attested = append(attested, line)
		if i%100 == 0 {
			line += " ANY"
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

func TestRunAttestDiff(t *testing.T) {
	const pathDrift = "- PATH $BIN\n+ PATH \n"
	for _, c := range []struct {
		name    string
		change  func(f *fixture)
		args    string
		rc      int
		out     string
		errPart string
	}{
		{name: "unchanged"},
		{name: "changed", rc: 1, change: func(f *fixture) { f.WriteTier(false, "deny git push ANY\nallow rm ANY\n") },
			out: "- allow \"git\" \"status\" ANY\n+ allow \"rm\" ANY\n"},
		{name: "PATH drift", rc: 1, change: func(f *fixture) { f.Setenv("PATH", "") }, out: pathDrift},
		{name: "global unattested", rc: 1, change: func(f *fixture) { os.Remove(f.tier(true).recordPath()) }, errPart: "global"},
		{name: "trust", rc: 1, change: func(f *fixture) {
			f.WriteTier(false, "trust node_modules/.bin\ntrust 'bin\r\x1b[2K'\ndeny git push ANY\nallow git status ANY\n")
		}, out: "+ trust \"$PROJ/bin\\r\\x1b[2K\"\n+ trust \"$PROJ/node_modules/.bin\"\n"},
		{name: "no record", rc: 1, change: func(f *fixture) {
			f.WriteTier(false, "deny git push ANY\n")
			os.Remove(f.tier(false).recordPath())
		}, out: "+ deny \"git\" \"push\" ANY\n", errPart: ""},
		{name: "global, in the sandbox", args: "--global", change: func(f *fixture) { f.Setenv("NONO_CAP_FILE", "/tmp/cap") }},
		{name: "global PATH drift", args: "--global", rc: 1, change: func(f *fixture) { f.Setenv("PATH", "") }, out: pathDrift},
		{name: "tampered rules", rc: 1, change: func(f *fixture) {
			f.WriteTier(false, "allow rm ANY\n")
			f.TamperRecord(f.tier(false).recordPath(), "rules", `allow "rm" ANY`)
		}, errPart: "does not match its hash"},
		{name: "old format", rc: 1, change: func(f *fixture) { f.TamperRecord(f.tier(false).recordPath(), "norm-version", "1") }, errPart: "may differ only in format"},
		{name: "unreadable", args: "/no/such/file", rc: 2},
		{name: "malformed", rc: 2, change: func(f *fixture) { f.WriteTier(false, "wat is this\n") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).install("sandbox nono\nproject-trust under-cwd\ntrust $BIN\n", "deny git push ANY\nallow git status ANY\n")
			if c.change != nil {
				c.change(f)
			}
			if c.args == "" {
				c.args = f.tier(false).abs
			}
			f.run(c.rc, "", c.errPart, "attest", "--diff", c.args)
			if !strings.HasSuffix(f.out, f.Expand(c.out)) {
				t.Errorf("output:\n%s\nwant suffix:\n%s", f.out, f.Expand(c.out))
			}
			if c.name == "no record" && !strings.Contains(f.out, "no attestation record") {
				t.Errorf("missing the hint: %s", f.out)
			}
		})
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
