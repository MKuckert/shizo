package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Pure text conventions of the agent loop: repository names, "Blocked by"
// references and the PR's issue link. Who may approve is decided in gate.go.

// repo is a GitHub repository, given as OWNER/NAME.
type repo struct{ Owner, Name string }

func parseRepo(s string) (repo, bool) {
	owner, name, ok := strings.Cut(s, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return repo{}, false
	}
	return repo{owner, name}, true
}

func (r repo) String() string { return r.Owner + "/" + r.Name }

var (
	blockedHeadingRe = regexp.MustCompile(`(?i)^#+\s*blocked by\s*:?\s*$`)
	blockedLineRe    = regexp.MustCompile(`(?i)^[*_]*blocked by[*_]*\s*:[*_]*(.*)$`)
	listItemRe       = regexp.MustCompile(`^[-*]\s*#(\d+)`)
	issueRefRe       = regexp.MustCompile(`#(\d+)`)
)

// bodyBlockers reads the fallback dependency convention of
// docs/agents/issue-tracker.md from an issue body: "Blocked by: #1, #2"
// lines, and "## Blocked by" sections listing "- #3" items.
func bodyBlockers(body string) []int {
	var out []int
	add := func(ref string) {
		if n, err := strconv.Atoi(ref); err == nil && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	inSection := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case blockedHeadingRe.MatchString(line):
			inSection = true
		case strings.HasPrefix(line, "#"):
			inSection = false
		case inSection:
			if m := listItemRe.FindStringSubmatch(line); m != nil {
				add(m[1])
			}
		default:
			if m := blockedLineRe.FindStringSubmatch(line); m != nil {
				for _, r := range issueRefRe.FindAllStringSubmatch(m[1], -1) {
					add(r[1])
				}
			}
		}
	}
	return out
}

// prLink is the line the host appends to the agent's PR. The agent never
// sees the issue number, so it cannot write the link itself.
func prLink(n int) string { return fmt.Sprintf("Closes #%d", n) }

// linkedBody returns body with the issue link appended, or ok=false if the
// body already carries it.
func linkedBody(body string, n int) (string, bool) {
	link := prLink(n)
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == link {
			return body, false
		}
	}
	if body = strings.TrimRight(body, "\n"); body != "" {
		body += "\n\n"
	}
	return body + link + "\n", true
}
