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
	const source = "package p\n\nfunc small(n int) bool {\n\tif n < 10 {\n\t\treturn true\n\t}\n\treturn false\n}\n"
	writeModule(t, dir, map[string]string{
		"p.go":      source,
		"q.go":      "package p\n\nfunc unused(a bool) bool { return a || a }\n",
		"p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestSmall(t *testing.T) {\n\tif !small(1) {\n\t\tt.Fail()\n\t}\n}\n",
	})

	check := func(want string, only ...string) {
		t.Helper()
		var out strings.Builder
		if err := runPackage(dir, only, &out); err != nil || out.String() != want {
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

	if err := runPackage(dir, []string{"none.go"}, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "no file none.go") {
		t.Errorf("unknown file: %v", err)
	}
	writeModule(t, dir, map[string]string{"p.go": strings.Replace(source, "10", "0", 1)})
	if err := runPackage(dir, nil, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "must pass") {
		t.Errorf("failing tests: %v", err)
	}
}

func TestRunReportsEachPackage(t *testing.T) {
	dir := t.TempDir()
	for name, limit := range map[string]string{"a": "10", "b": "20"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeModule(t, filepath.Join(dir, name), map[string]string{
			"p.go":      "package p\n\nfunc small(n int) bool { return n < " + limit + " }\n",
			"q.go":      "package p\n\nfunc unused(a bool) bool { return a || a }\n",
			"p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestSmall(t *testing.T) {\n\tif !small(1) || small(99) {\n\t\tt.Fail()\n\t}\n}\n",
		})
	}
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	var out strings.Builder
	if err := run([]string{a + "/p.go", b + "/", a + "/q.go"}, &out); err != nil {
		t.Fatal(err)
	}
	const summary = "The tests notice 2 of 6 planted bugs. They miss 4:\n"
	if got := out.String(); strings.Count(got, summary) != 2 || !strings.HasPrefix(got, "## "+a+"\n\n"+summary) || !strings.Contains(got, "\n\n## "+b+"\n\n"+summary) {
		t.Errorf("got\n%s", got)
	}
	for _, paths := range [][]string{{a, a + "/p.go"}, {a + "/p.go", a}} {
		out.Reset()
		if err := run(paths, &out); err != nil || !strings.HasPrefix(out.String(), "## "+a+"\n\n"+summary) {
			t.Errorf("%q must test the whole package: %v\n%s", paths, err, out.String())
		}
	}
	if err := run([]string{a, dir + "/none"}, &out); err == nil || !strings.Contains(err.Error(), "none") {
		t.Errorf("unknown package: %v", err)
	}
}

func TestSurvivesNeedsARun(t *testing.T) {
	s := &suite{bin: "/no/such/tests", dir: t.TempDir()}
	if _, err := s.survives(1, []string{"TestSmall"}); !errors.Is(err, errNotStarted) {
		t.Errorf("tests that cannot start must not count as noticing a bug: %v", err)
	}
}

func TestRunUsesFuzzSeedsAndExamples(t *testing.T) {
	dir := t.TempDir()
	writeModule(t, dir, map[string]string{
		"p.go": "package p\n\nimport \"fmt\"\n\nfunc small(n int) bool { return n < 10 }\n\nfunc hello() {\n\tfmt.Println(\"hi\")\n}\n",
		"p_test.go": "package p\n\nimport \"testing\"\n\nfunc FuzzSmall(f *testing.F) {\n\tf.Add(1, true)\n\tf.Add(20, false)\n" +
			"\tf.Fuzz(func(t *testing.T, n int, want bool) {\n\t\tif small(n) != want {\n\t\t\tt.Fail()\n\t\t}\n\t})\n}\n\n" +
			"func Example_hello() {\n\thello()\n\t// Output: hi\n}\n",
	})
	var out strings.Builder
	if err := runPackage(dir, nil, &out); err != nil || !strings.HasPrefix(out.String(), "The tests notice 3 of 3 ") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

func TestRunForcesConditionsWithoutEvaluating(t *testing.T) {
	dir := t.TempDir()
	writeModule(t, dir, map[string]string{
		"p.go":      "package p\n\nvar calls int\n\nfunc called() bool { calls++; return true }\n\nfunc f() {\n\tif called() {\n\t\treturn\n\t}\n}\n",
		"p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {\n\tif f(); calls != 1 {\n\t\tt.Fail()\n\t}\n}\n",
	})
	var out strings.Builder
	if err := runPackage(dir, nil, &out); err != nil || !strings.HasPrefix(out.String(), "The tests notice 2 of 2 ") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

func TestRunRejectsTestsThatDependOnEachOther(t *testing.T) {
	dir := t.TempDir()
	writeModule(t, dir, map[string]string{
		"p.go": "package p\n\nvar ready bool\n\nfunc prepare() {\n\tready = true\n}\n",
		"p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { prepare() }\n\n" +
			"func TestB(t *testing.T) {\n\tif !ready {\n\t\tt.Fail()\n\t}\n}\n",
	})
	if err := runPackage(dir, nil, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "TestB must also pass on its own") {
		t.Errorf("got %v", err)
	}
}

func writeModule(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	files["go.mod"] = "module p\n\ngo 1.27\n"
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
