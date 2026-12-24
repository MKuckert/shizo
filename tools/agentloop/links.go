package main

import (
	"fmt"
	"strings"
)

type repo struct{ Owner, Name string }

func parseRepo(s string) (repo, bool) {
	owner, name, ok := strings.Cut(s, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return repo{}, false
	}
	return repo{owner, name}, true
}

func (r repo) String() string { return r.Owner + "/" + r.Name }

func prLink(n int) string { return fmt.Sprintf("Closes #%d", n) }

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
