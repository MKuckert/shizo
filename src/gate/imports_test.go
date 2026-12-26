package gate

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestGateImports(t *testing.T) {
	allowed := []string{
		"cmp", "crypto/sha256", "encoding/hex", "errors", "fmt", "io", "maps", "mvdan.cc/sh/v3/syntax",
		"os", "path/filepath", "slices", "strconv", "strings", "syscall", "time", "unicode/utf8",
	}
	files, err := filepath.Glob("*.go")
	if err != nil || !slices.Contains(files, "policy.go") {
		t.Fatalf("no sources: %q, %v", files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); !slices.Contains(allowed, path) {
				t.Errorf("%s: the gate must not import %s (docs/ARCHITECTURE.md \"Packages\")", name, path)
			}
		}
	}
}
