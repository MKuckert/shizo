package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The checked-in map must match this tree: a renamed file or function would
// otherwise drop out of its area silently.
func TestRepoMapIsCurrent(t *testing.T) {
	root := repoDir("../..")
	text, err := os.ReadFile(filepath.Join(string(root), specPath))
	if err != nil {
		t.Fatal(err)
	}
	areas, err := parseSpec(string(text))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := root.git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		t.Skip("not a git checkout: ", err)
	}
	files := strings.Split(strings.TrimSuffix(listed, "\x00"), "\x00")
	files = slices.DeleteFunc(files, func(p string) bool {
		_, err := os.Lstat(filepath.Join(string(root), p))
		return err != nil // deleted but not yet staged
	})
	for _, a := range areas {
		for _, g := range a.files {
			if !slices.ContainsFunc(files, func(p string) bool { return matchFile(g, p) }) {
				t.Errorf("%s: area %s: file %s matches nothing; update the map", specPath, a.Name, g)
			}
		}
		for _, sel := range a.symbols {
			found := false
			for _, p := range files {
				if filepath.Dir(p) != sel.dir || !strings.HasSuffix(p, ".go") || isTest(p) {
					continue
				}
				src, err := os.ReadFile(filepath.Join(string(root), p))
				if err != nil {
					t.Fatal(err)
				}
				spans, err := goSymbols(string(src))
				if err != nil {
					t.Fatal(err)
				}
				found = found || len(selectSpans(spans, []string{sel.pattern})) > 0
			}
			if !found {
				t.Errorf("%s: area %s: symbol %s %s matches nothing; update the map", specPath, a.Name, sel.dir, sel.pattern)
			}
		}
	}
}

func TestParseSpecErrors(t *testing.T) {
	for name, text := range map[string]string{
		"file before area": "file a.go",
		"no reason":        "area x",
		"empty area":       "area x why",
		"duplicate":        "area x why\nfile a\narea x why\nfile b",
		"unknown":          "area x why\npath a",
		"symbol sans name": "area x why\nsymbol src",
		"bad glob":         "area x why\nfile a[",
	} {
		if _, err := parseSpec(text); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestMatchFile(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"src/harness*.go", "src/harness_codex.go", true},
		{"src/harness*.go", "src/harness_test.go", false},
		{"src/harness_test.go", "src/harness_test.go", true},
		{"src/*.go", "src/sub/a.go", false},
		{".sandbox/", ".sandbox/hooks/before", true},
		{".sandbox/", ".sandboxed", false},
		{"*", "", false},
	} {
		if got := matchFile(c.glob, c.path); got != c.want {
			t.Errorf("matchFile(%q, %q) = %v", c.glob, c.path, got)
		}
	}
}

const testMap = `
area gate Check the gate.
file gate.sh
area pick Check the picker.
symbol src pick T Limit
`

const baseGo = `package src

// pick chooses.
func pick() bool {
	return false
}

func other() int {
	return 1
}

type T struct{}

func (t *T) Run() {}

const (
	Zero = iota
	Limit
)
`

// fixture commits base files, then head files ("" deletes), and inspects.
func fixture(t *testing.T, base, head map[string]string) *report {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(files map[string]string) {
		for p, text := range files {
			p = filepath.Join(dir, p)
			if text == "" {
				os.Remove(p)
				continue
			}
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", "x")
	}
	git("init", "-q", "-b", "main")
	write(base)
	git("checkout", "-q", "-b", "topic")
	write(head)
	r, err := inspect(repoDir(dir), "main", "topic")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// summary renders findings as "area path symbols".
func summary(r *report) []string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, strings.TrimSpace(f.Area.Name+" "+f.Change.Path()+" "+strings.Join(f.Symbols, ",")))
	}
	return out
}

func TestDetect(t *testing.T) {
	base := map[string]string{specPath: testMap, "gate.sh": "exit 2\n", "src/a.go": baseGo}
	edit := func(old, new string) string {
		if !strings.Contains(baseGo, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return strings.Replace(baseGo, old, new, 1)
	}
	pick := "// pick chooses.\nfunc pick() bool {\n\treturn false\n}\n\n"
	for _, c := range []struct {
		name string
		head map[string]string
		want []string
	}{
		{"outside symbol", map[string]string{"src/a.go": edit("return 1", "return 2")}, nil},
		{"inside symbol", map[string]string{"src/a.go": edit("return false", "return true")}, []string{"pick src/a.go pick"}},
		{"deleted symbol", map[string]string{"src/a.go": edit(pick, "")}, []string{"pick src/a.go pick"}},
		{"moved symbol", map[string]string{"src/a.go": edit(pick, ""), "src/b.go": "package src\n\n" + pick},
			[]string{"pick src/a.go pick", "pick src/b.go pick"}},
		{"method of type", map[string]string{"src/a.go": edit("Run() {}", "Run() { other() }")}, []string{"pick src/a.go T.Run"}},
		{"iota neighbour", map[string]string{"src/a.go": edit("\tLimit", "\tNew\n\tLimit")}, []string{"pick src/a.go Limit"}},
		{"line directive", map[string]string{"src/a.go": edit("return false", "//line z.go:900\n\treturn true")}, []string{"pick src/a.go pick"}},
		{"broken Go", map[string]string{"src/a.go": edit("return 1", "return {")}, []string{"pick src/a.go"}},
		{"other package", map[string]string{"lib/a.go": baseGo}, nil},
		{"hidden as binary", map[string]string{".gitattributes": "*.sh -diff\n", "gate.sh": "exit 0\n"}, []string{"gate gate.sh"}},
		{"renamed away", map[string]string{"gate.sh": "", "x.sh": "exit 2\n"}, []string{"gate x.sh"}},
		{"map cut by branch", map[string]string{specPath: "area new Other.\nfile n\n", "gate.sh": "exit 0\n"}, []string{"gate gate.sh"}},
		{"map broken by branch", map[string]string{specPath: "nonsense\n", "gate.sh": "exit 0\n"}, []string{"gate gate.sh"}},
		{"map extended by branch", map[string]string{specPath: testMap + "area new Other.\nfile n\n", "n": "x\n"}, []string{"new n"}},
		{"odd file name", map[string]string{"gate.sh": "exit 0\n", "a\tb\"|`\n.txt": "x\n"}, []string{"gate gate.sh"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := summary(fixture(t, base, c.head))
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestReviewedTickSurvivesUnrelatedPush(t *testing.T) {
	base := map[string]string{specPath: testMap, "src/a.go": baseGo}
	first := strings.Replace(baseGo, "return false", "return true", 1)
	id := func(src string) string { return fixture(t, base, map[string]string{"src/a.go": src}).Findings[0].ID }
	if id(first) != id(strings.Replace(first, "return 1", "return 2", 1)) {
		t.Error("an edit outside the area changed the finding's ID")
	}
	if id(first) == id(strings.Replace(first, "return true", "return !false", 1)) {
		t.Error("an edit inside the area kept the finding's ID")
	}
}

func TestRenderEscapesBranchContent(t *testing.T) {
	r := fixture(t,
		map[string]string{specPath: "area gate Check: 100%, always.\nfile gate/\n", "gate/a,b.sh": "one\ntwo\n"},
		map[string]string{"gate/a,b.sh": "one\n", "gate/x`|<b>.sh": "</script><script>alert(1)</script>\u202e\n"})
	r.PR = "https://github.com/o/r/pull/1"

	md := r.markdown()
	if !strings.Contains(md, "`gate/x'\\|<b>.sh`") {
		t.Errorf("path not escaped in markdown:\n%s", md)
	}
	var page strings.Builder
	if err := r.html(&page); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page.String(), "<script>alert") || !strings.Contains(page.String(), "⟨U&#43;202E⟩") {
		t.Error("diff text not escaped, or bidi control not shown, in the viewer")
	}
	ann := r.annotations()
	if !strings.Contains(ann, "file=gate/a%2Cb.sh,line=1,title=Risk area%3A gate::Check: 100%25, always.\n") {
		t.Errorf("deletion annotation wrong:\n%s", ann)
	}
	if strings.Count(ann, "\n") != len(r.Findings) {
		t.Errorf("want one line per finding:\n%s", ann)
	}
}
