package main

import (
	"os"
	"path/filepath"
)

func operatorRoot() string {
	if d := os.Getenv("SHIZO_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".shizo")
}

func globalRulesPath() string { return filepath.Join(operatorRoot(), "global", "rules") }

func attestDirIn(root string) string { return filepath.Join(root, "attestations") }

func engineDirIn(root string) string { return filepath.Join(root, "engine") }

func projectRulesPathFor(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ".shizo")
}

func logDir() string {
	return filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
}
