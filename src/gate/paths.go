package gate

import (
	"os"
	"path/filepath"
	"strings"
)

func OperatorRoot() string {
	if d := os.Getenv("SHIZO_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".shizo")
}

func GlobalRulesPath() string { return filepath.Join(OperatorRoot(), "global", "rules") }

func AttestDirIn(root string) string { return filepath.Join(root, "attestations") }

func ProjectRulesPathFor(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ".shizo")
}

func within(path, base string) bool {
	if base == "" {
		return false
	}
	base = filepath.Clean(base)
	return path == base || strings.HasPrefix(path, base+string(os.PathSeparator))
}
