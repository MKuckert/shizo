package main

import (
	"fmt"
	"strings"
)

// Repository names and the PR's issue link. Which issues are eligible is
// decided in gate.go.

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
