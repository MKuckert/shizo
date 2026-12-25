package main

import (
	"bytes"
	"fmt"
	"os"

	shizo "shizo"
)

// SKILL.md must open with YAML frontmatter, so the marker goes at the end.
const skillMarkerFmt = "<!-- shizo install: sha256=%x -->\n"

func renderSkill(src []byte) []byte { return withMarker(src, skillMarkerFmt) }

func isSkillRender(b []byte) bool { return hasMarker(b, skillMarkerFmt) }

func installSkill(path string) (string, error) {
	rendered := renderSkill(shizo.Skill)
	verb := "installed"
	fi, err := os.Lstat(path)
	if err == nil {
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("%s already exists and is not a regular file — remove or move it first", path)
		}
		cur, err := os.ReadFile(path)
		switch {
		case err != nil:
			return "", err
		case bytes.Equal(cur, rendered):
			return alreadyInstalled, nil
		case !isSkillRender(cur):
			return "", fmt.Errorf("%s already exists with different content — remove or move it first", path)
		}
		verb = "updated"
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return verb + " skill", atomicWrite(path, rendered, 0o644)
}
