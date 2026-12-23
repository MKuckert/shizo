package main

import (
	"os"
	"path/filepath"
)

// Install layout (§0). The hook reads its rules and records through these paths.

func installRoot() string {
	if d := os.Getenv("SHIZO_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".shizo")
}

func globalRulesPath() string { return filepath.Join(installRoot(), "global", "rules") }

// attestDirIn is where a tier's .attest records live under an install root.
func attestDirIn(root string) string { return filepath.Join(root, "attestations") }

// engineDirIn is where the binary + shizo.sh wrapper are installed.
func engineDirIn(root string) string { return filepath.Join(root, "engine") }

func projectRulesPathFor(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Join(cwd, ".shizo")
}

func logDir() string {
	return filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
}
