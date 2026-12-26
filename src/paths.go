package main

import (
	"os"
	"path/filepath"
)

func engineDirIn(root string) string { return filepath.Join(root, "engine") }

func logDir() string {
	return filepath.Join(os.Getenv("HOME"), ".shizo", "logs")
}
