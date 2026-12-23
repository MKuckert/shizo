package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	shizo "shizo"
)

// `shizo install claude-skill|agents-skill`: copies the embedded agent skill.

// skillMarkerFmt is the trailing line renderSkill appends: the sha256 of every
// byte before it. SKILL.md must open with YAML frontmatter, so the marker
// goes at the end, as an HTML comment markdown renderers hide.
const skillMarkerFmt = "<!-- shizo install: sha256=%x -->\n"

// renderSkill returns src followed by its checksum marker. Pure.
func renderSkill(src []byte) []byte { return withMarker(src, skillMarkerFmt) }

// isSkillRender reports whether b is an untouched skill render from any shizo
// version (see hasMarker). Pure.
func isSkillRender(b []byte) bool { return hasMarker(b, skillMarkerFmt) }

// skillTarget is <root>/skills/shizo/SKILL.md, root (.claude or .agents)
// relative to the cwd or, with global, under $HOME.
func skillTarget(root string, global bool) string {
	p := filepath.Join(root, "skills", "shizo", "SKILL.md")
	if global {
		return filepath.Join(os.Getenv("HOME"), p)
	}
	return p
}

// installSkill writes the embedded agent skill to target. Idempotent and
// never-clobber: an identical file is left alone, an untouched previous render
// (isSkillRender) is updated, anything else — a hand edit, a foreign file, a
// symlink or other non-regular file (Lstat, never followed) — is refused.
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
	if err := atomicWrite(target, rendered); err != nil {
		fmt.Fprintf(stderr, "install: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s skill -> %s\n", verb, target)
	return 0
}
