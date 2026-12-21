package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Pure eligibility logic of the agent loop (docs/agents/agent-loop.md).
// No I/O here: main.go fetches, these functions decide.

const readyLabel = "ready-for-agent"

// excludedLabels never get picked, whatever else the issue carries.
var excludedLabels = []string{"needs-triage", "needs-info", "ready-for-human", "wontfix"}

type label struct {
	Name string `json:"name"`
}

type issue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Labels      []label   `json:"labels"`
	CreatedAt   time.Time `json:"created_at"`
	PullRequest *struct{} `json:"pull_request"`
	// Nil when GitHub omits the summary: blockers unknown, so ineligible.
	Dependencies *struct {
		BlockedBy int `json:"blocked_by"`
	} `json:"issue_dependencies_summary"`
}

func (i issue) has(name string) bool {
	return slices.ContainsFunc(i.Labels, func(l label) bool { return l.Name == name })
}

// candidates keeps the open, unblocked ready-for-agent issues and sorts them
// in selection order: P1 first, then area:fail-closed, then oldest first.
func candidates(all []issue) []issue {
	var out []issue
	for _, i := range all {
		if i.PullRequest != nil || !i.has(readyLabel) || i.Dependencies == nil || i.Dependencies.BlockedBy != 0 {
			continue
		}
		if slices.ContainsFunc(excludedLabels, i.has) {
			continue
		}
		out = append(out, i)
	}
	rank := func(i issue, name string) int {
		if i.has(name) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b issue) int {
		return cmp.Or(
			cmp.Compare(rank(a, "P1"), rank(b, "P1")),
			cmp.Compare(rank(a, "area:fail-closed"), rank(b, "area:fail-closed")),
			a.CreatedAt.Compare(b.CreatedAt),
			cmp.Compare(a.Number, b.Number),
		)
	})
	return out
}

type event struct {
	Event string `json:"event"`
	Actor *struct {
		Login string `json:"login"`
	} `json:"actor"`
	Label *struct {
		Name string `json:"name"`
	} `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// approved applies the prompt-injection checks: the latest labeled
// ready-for-agent event's actor must be allowlisted, and neither the body
// (lastEdited, nil if never edited) nor the title (renamed events) may have
// changed at or after that event. An empty reason means approved.
func approved(events []event, lastEdited *time.Time, labelers []string) string {
	var at *event
	for k := range events {
		e := &events[k]
		if e.Event == "labeled" && e.Label != nil && e.Label.Name == readyLabel &&
			(at == nil || !e.CreatedAt.Before(at.CreatedAt)) {
			at = e
		}
	}
	if at == nil {
		return "no " + readyLabel + " label event"
	}
	if at.Actor == nil || !slices.Contains(labelers, at.Actor.Login) {
		login := "<unknown>"
		if at.Actor != nil {
			login = at.Actor.Login
		}
		return fmt.Sprintf("%s applied by %s, not on the labeler allowlist", readyLabel, login)
	}
	if lastEdited != nil && !lastEdited.Before(at.CreatedAt) {
		return "body edited after " + readyLabel + " was applied"
	}
	for _, e := range events {
		if e.Event == "renamed" && !e.CreatedAt.Before(at.CreatedAt) {
			return "title changed after " + readyLabel + " was applied"
		}
	}
	return ""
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

// splitList parses a comma-separated allowlist, dropping blanks.
func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
