package gate

import (
	"go/build"
	"slices"
	"testing"
)

func TestGateImports(t *testing.T) {
	want := []string{
		"cmp", "crypto/sha256", "encoding/hex", "errors", "fmt", "io", "maps", "mvdan.cc/sh/v3/syntax",
		"os", "path/filepath", "slices", "strconv", "strings", "syscall", "time", "unicode/utf8",
	}
	pkg, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range pkg.Imports {
		if !slices.Contains(want, name) {
			t.Errorf("the gate must not import %s (docs/ARCHITECTURE.md \"Packages\")", name)
		}
	}
}
