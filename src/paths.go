package main

import (
	"os"
	"path/filepath"
)

// Install layout (§0). installRoot and globalRulesPath follow $SHIZO_DIR and
// $HOME, so they are for operator commands only: the hook takes its root from
// hookRootFn (main.go), which an agent's environment cannot redirect.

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

// projectRulesPathFor names the project tier of dir: the session's project
// directory in the hook, the working directory in operator commands.
func projectRulesPathFor(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ".shizo")
}

func logDir() string {
	return filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
}
