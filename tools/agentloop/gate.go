package main

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Pure eligibility logic of the agent loop (docs/agents/agent-loop.md).
// No I/O here: main.go fetches, these functions decide.

// Labels the loop reads or writes (docs/agents/triage-labels.md).
const (
	labelReady         = "ready-for-agent"
	labelReadyForHuman = "ready-for-human"
	labelP1            = "P1"
	labelFailClosed    = "area:fail-closed"
)

// excludedLabels never get picked, whatever else the issue carries.
var excludedLabels = []string{"needs-triage", "needs-info", labelReadyForHuman, "wontfix"}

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

type label struct {
	Name string `json:"name"`
}

type user struct {
	Login string `json:"login"`
}

type dependencies struct {
	BlockedBy int `json:"blocked_by"`
}

type issue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Labels      []label   `json:"labels"`
	CreatedAt   time.Time `json:"created_at"`
	PullRequest *struct{} `json:"pull_request"`
	// Nil when GitHub omits the summary: blockers unknown, so ineligible.
	Dependencies *dependencies `json:"issue_dependencies_summary"`
}

func (i issue) has(name string) bool {
	return slices.ContainsFunc(i.Labels, func(l label) bool { return l.Name == name })
}

// candidates keeps the open ready-for-agent issues without open native
// blockers and sorts them in selection order: P1 first, then the
// fail-closed cluster, then oldest first.
func candidates(all []issue) []issue {
	var out []issue
	for _, i := range all {
		if i.PullRequest != nil || !i.has(labelReady) || i.Dependencies == nil || i.Dependencies.BlockedBy != 0 {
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
			cmp.Compare(rank(a, labelP1), rank(b, labelP1)),
			cmp.Compare(rank(a, labelFailClosed), rank(b, labelFailClosed)),
			a.CreatedAt.Compare(b.CreatedAt),
			cmp.Compare(a.Number, b.Number),
		)
	})
	return out
}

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

type event struct {
	Event     string    `json:"event"`
	Actor     *user     `json:"actor"`
	Label     *label    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// rejectReason applies the prompt-injection checks and returns why the issue
// is not approved, or "" if it is: the latest labeled ready-for-agent
// event's actor must be allowlisted, and neither the body (lastEdited, nil
// if never edited) nor the title (renamed events) may have changed at or
// after that event.
func rejectReason(events []event, lastEdited *time.Time, labelers []string) string {
	var at *event
	for k := range events {
		e := &events[k]
		if e.Event == "labeled" && e.Label != nil && e.Label.Name == labelReady &&
			(at == nil || !e.CreatedAt.Before(at.CreatedAt)) {
			at = e
		}
	}
	if at == nil {
		return "no " + labelReady + " label event"
	}
	if at.Actor == nil || !slices.Contains(labelers, at.Actor.Login) {
		login := "<unknown>"
		if at.Actor != nil {
			login = at.Actor.Login
		}
		return fmt.Sprintf("%s applied by %s, not on the labeler allowlist", labelReady, login)
	}
	if lastEdited != nil && !lastEdited.Before(at.CreatedAt) {
		return "body edited after " + labelReady + " was applied"
	}
	for _, e := range events {
		if e.Event == "renamed" && !e.CreatedAt.Before(at.CreatedAt) {
			return "title changed after " + labelReady + " was applied"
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
