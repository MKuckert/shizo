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

const (
	labelReady         = "ready-for-agent"
	labelReadyForHuman = "ready-for-human"
	labelP1            = "P1"
	labelFailClosed    = "area:fail-closed"
)

var excludedLabels = []string{labelNeedsTriage, "needs-info", labelReadyForHuman, "wontfix"}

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

const runBranchPrefix = "agent/run-"

func (p pull) gates() bool {
	return !p.Draft || strings.HasPrefix(p.Head.Ref, runBranchPrefix)
}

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

type event struct {
	Event     string    `json:"event"`
	Actor     *user     `json:"actor"`
	Label     *label    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

func latestReadyLabel(events []event) *event {
	var at *event
	for k := range events {
		e := &events[k]
		if e.Event == "labeled" && e.Label != nil && e.Label.Name == labelReady &&
			(at == nil || !e.CreatedAt.Before(at.CreatedAt)) {
			at = e
		}
	}
	return at
}

func rejectReason(events []event, lastEdited *time.Time, labelers []string) string {
	at := latestReadyLabel(events)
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

// GitHub can set an issue's updated_at slightly after the label event that
// caused it.
const approvalLag = 5 * time.Second

type restIssue struct {
	issue
	User      *user     `json:"user"`
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updated_at"`
}

// cloudRejectReason adds the checks that stand in for lastEditedAt, which REST
// lacks (docs/agents/cloud-loop.md "Approval").
func cloudRejectReason(events []event, i restIssue, labelers []string) string {
	if reason := rejectReason(events, nil, labelers); reason != "" {
		return reason
	}
	approved := latestReadyLabel(events).CreatedAt
	switch {
	case i.Title == "" || i.User == nil || i.UpdatedAt.IsZero() || approved.IsZero():
		return "incomplete answer from GitHub"
	case i.State != "open" || !i.has(labelReady):
		return "closed, or " + labelReady + " removed"
	case !slices.Contains(labelers, i.User.Login):
		return "author is not on the labeler allowlist"
	case i.UpdatedAt.Before(approved):
		return "issue text is older than its " + labelReady + " label"
	case i.UpdatedAt.After(approved.Add(approvalLag)):
		return "issue changed or got a comment after " + labelReady + " was applied"
	}
	return ""
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

var (
	blockedHeadingRe = regexp.MustCompile(`(?i)^#+\s*blocked by\s*:?\s*$`)
	blockedLineRe    = regexp.MustCompile(`(?i)^[*_]*blocked by[*_]*\s*:[*_]*(.*)$`)
	listItemRe       = regexp.MustCompile(`^[-*]\s*#(\d+)`)
	issueRefRe       = regexp.MustCompile(`#(\d+)`)
)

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
