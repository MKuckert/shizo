package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPlant(t *testing.T) {
	for _, c := range []struct {
		body string
		want []string
	}{
		{"if a && (b || !a) { return true }", []string{"a → true", "a → false", "b → true", "b → false", "!a → true", "!a → false"}},
		{"for a { f() }", []string{"a → false", "f() → removed"}},
		{"for { f() }", []string{"f() → removed"}},
		{"switch { case a: b = a; f() }", []string{"a → true", "a → false", "b = a → removed", "f() → removed"}},
		{"switch a { case b: }", nil},
		{"return n+1 == 2", []string{"n+1 == 2 → true", "n+1 == 2 → false"}},
		{"n++; x := a; _ = func() bool { return x || b }", []string{
			"_ = func() bool { return x || b } → removed", "x → true", "x → false", "b → true", "b → false"}},
		{"panic(n)", nil},
	} {
		src := "package p\n\nfunc g(a, b bool, n int) bool {\n" + c.body + "\nreturn a\n}\n"
		out, mutants, err := plant("p.go", []byte(src), 7)
		if err != nil {
			t.Errorf("%s: %v\n%s", c.body, err, out)
			continue
		}
		var got []string
		for i, m := range mutants {
			got = append(got, m.change)
			if m.id != 7+i || m.fn != "g" || m.file != "p.go" || m.line != 4 {
				t.Errorf("%s: %+v", c.body, m)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.body, got, c.want)
		}
	}
	if _, _, err := plant("p.go", []byte("package"), 1); err == nil {
		t.Error("broken source must be an error")
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const source = "package p\n\nfunc small(n int) bool {\n\tif n < 10 {\n\t\treturn true\n\t}\n\treturn false\n}\n"
	write("go.mod", "module p\n\ngo 1.27\n")
	write("p.go", source)
	write("q.go", "package p\n\nfunc unused(a bool) bool { return a || a }\n")
	write("p_test.go", "package p\n\nimport \"testing\"\n\nfunc TestSmall(t *testing.T) {\n\tif !small(1) {\n\t\tt.Fail()\n\t}\n}\n")

	check := func(want string, only ...string) {
		t.Helper()
		var out strings.Builder
		if err := run(dir, only, &out); err != nil || out.String() != want {
			t.Errorf("%v: %v, got\n%s\nwant\n%s", only, err, out.String(), want)
		}
	}
	const inP = "\n### p.go\n\n- line 4, small: ``n < 10 → true``\n"
	check("The tests notice 1 of 2 planted bugs. They miss 1:\n"+inP, "p.go")
	check("The tests notice 1 of 6 planted bugs. They miss 5:\n" + inP + "\n### q.go\n\n" +
		strings.Repeat("- line 3, unused: ``a → true`` (no test runs this)\n- line 3, unused: ``a → false`` (no test runs this)\n", 2))
	if got, _ := os.ReadFile(filepath.Join(dir, "p.go")); string(got) != source {
		t.Errorf("the source changed:\n%s", got)
	}

	if err := run(dir, []string{"none.go"}, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "no file none.go") {
		t.Errorf("unknown file: %v", err)
	}
	write("p.go", strings.Replace(source, "10", "0", 1))
	if err := run(dir, nil, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "must pass") {
		t.Errorf("failing tests: %v", err)
	}
}

func TestSurvivesNeedsARun(t *testing.T) {
	s := &suite{bin: "/no/such/tests", dir: t.TempDir()}
	if _, err := s.survives(1, []string{"TestSmall"}); !errors.Is(err, errNotStarted) {
		t.Errorf("tests that cannot start must not count as noticing a bug: %v", err)
	}
}
