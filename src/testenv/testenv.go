package testenv

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type Env struct {
	*testing.T
	Root, Proj, Bin string
}

func New(t *testing.T) *Env {
	t.Helper()
	e := &Env{T: t, Root: RealTempDir(t), Proj: RealTempDir(t), Bin: RealTempDir(t)}
	for k, v := range map[string]string{
		"SHIZO_DIR": e.Root, "HOME": RealTempDir(t), "PATH": e.Bin, "CLAUDE_PROJECT_DIR": e.Proj,
		"NONO_CAP_FILE": "", "EDITOR": "", "VISUAL": "",
	} {
		t.Setenv(k, v)
	}
	t.Chdir(e.Proj)
	return e
}

func (e *Env) Expand(s string) string {
	return strings.NewReplacer("$BIN", e.Bin, "$PROJ", e.Proj, "$ROOT", e.Root, "$HOME", os.Getenv("HOME")).Replace(s)
}

func (e *Env) Exe(names ...string) {
	e.Helper()
	for _, n := range names {
		WriteExe(e.T, e.Bin, n)
	}
}

func (e *Env) WriteTier(global bool, rules string) {
	e.Helper()
	path := filepath.Join(e.Proj, ".shizo")
	if global {
		path = filepath.Join(e.Root, "global", "rules")
	}
	WriteFile(e.T, "", path, e.Expand(rules))
}

func (e *Env) TamperRecord(path, field, value string) {
	e.Helper()
	head, rules, _ := strings.Cut(ReadFile(e.T, path), "\nrules\n")
	line := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(field) + ` .*$`)
	switch {
	case field == "rules":
		rules = e.Expand(value) + "\n"
	case line.MatchString(head):
		head = line.ReplaceAllLiteralString(head, field+" "+value)
	default:
		e.Fatalf("no field %q in %s", field, path)
	}
	WriteFile(e.T, "", path, head+"\nrules\n"+rules)
}

func WriteFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func WriteExe(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Chmod(WriteFile(t, dir, name, "#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func ReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func Chmod(t *testing.T, mode os.FileMode, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(p, 0o755) })
	}
}

func RealTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func Swap[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// Review Map reports any direct t.Skip as a test being switched off
// (docs/tooling/CI.md).
func Needs(t *testing.T, ok bool, why string) {
	t.Helper()
	if !ok {
		t.Skip(why)
	}
}

func NeedsNonRoot(t *testing.T) {
	t.Helper()
	Needs(t, os.Geteuid() != 0, "root bypasses file permissions, and sandbox nono denies everything as root")
}

var MalformedReasonRules = []string{
	`deny tool ANY reason`,
	`deny tool ANY reason # "text"`,
	`deny tool ANY reason ""`,
	`deny tool ANY reason '  '`,
	`deny tool ANY reason text`,
	`deny tool ANY reason te"xt"`,
	`deny tool ANY reason "a"'b'`,
	`deny tool ANY reason"a"`,
	`deny tool reason'a'`,
	`deny tool ANY reason"a"'b'`,
	`deny tool ANY reason"a"b`,
	`deny tool ANY reason$'a'`,
	`deny tool ANY reason "a" b`,
	`deny tool ANY reason "a" "b"`,
	`deny tool ANY reason "a" reason "b"`,
	`deny tool ANY reason reason "a"`,
	`deny tool reason "a" ANY`,
	`deny tool reason "a" HAS -x`,
	`deny tool HAS reason "a"`,
	`deny reason "a"`,
	`deny reason ANY`,
	`deny STDIN reason "a"`,
	`deny tool ANY reason "$x"`,
	`deny tool ANY reason "$(x)"`,
	"deny tool ANY reason \"`x`\"",
	`deny tool ANY reason $'a'`,
	`deny tool ANY reason $"a"`,
	`deny tool ANY reason "a`,
	"deny tool ANY reason \"a\x1b[2Kb\"",
	"deny tool ANY reason \"a\rb\"",
	"deny tool ANY reason \"a\u202eb\"",
	"deny tool ANY reason \"a\u2028b\"",
	"deny tool ANY reason \"a\x9bb\"",
	`allow tool ANY reason "a"`,
	`allow tool reason`,
	`allow tool reason x`,
	`ask tool ANY reason text`,
}
