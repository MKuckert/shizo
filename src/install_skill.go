package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	shizo "shizo"
)

// SKILL.md must open with YAML frontmatter, so the marker goes at the end.
const skillMarkerFmt = "<!-- shizo install: sha256=%x -->\n"

func renderSkill(src []byte) []byte { return withMarker(src, skillMarkerFmt) }

func isSkillRender(b []byte) bool { return hasMarker(b, skillMarkerFmt) }

func skillTarget(root string, global bool) string {
	p := filepath.Join(root, "skills", "shizo", "SKILL.md")
	if global {
		return filepath.Join(os.Getenv("HOME"), p)
	}
	return p
}

func installSkill(target string, stdout, stderr io.Writer) int {
	rendered := renderSkill(shizo.Skill)
	verb := "installed"
	fi, err := os.Lstat(target)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	case !fi.Mode().IsRegular():
		fmt.Fprintf(stderr, "install: %s already exists and is not a regular file — remove or move it first\n", target)
		return 1
	default:
		cur, err := os.ReadFile(target)
		if err != nil {
			fmt.Fprintf(stderr, "install: %v\n", err)
			return 1
		}
		if bytes.Equal(cur, rendered) {
			fmt.Fprintf(stdout, "already installed -> %s\n", target)
			return 0
		}
		if !isSkillRender(cur) {
			fmt.Fprintf(stderr, "install: %s already exists with different content — remove or move it first\n", target)
			return 1
		}
		verb = "updated"
	}
	if err := atomicWrite(target, rendered, 0o644); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s skill -> %s\n", verb, target)
	return 0
}
