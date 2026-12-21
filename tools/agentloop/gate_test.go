package main

import (
	"slices"
	"testing"
	"time"
)

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func mkIssue(n int, created string, blockedBy int, labels ...string) issue {
	i := issue{Number: n, CreatedAt: ts(created)}
	i.Dependencies = &struct {
		BlockedBy int `json:"blocked_by"`
	}{blockedBy}
	for _, l := range labels {
		i.Labels = append(i.Labels, label{l})
	}
	return i
}

func TestCandidates(t *testing.T) {
	noDeps := mkIssue(9, "2026-01-01T00:00:00Z", 0, readyLabel)
	noDeps.Dependencies = nil
	pr := mkIssue(10, "2026-01-01T00:00:00Z", 0, readyLabel)
	pr.PullRequest = &struct{}{}

	tests := []struct {
		name string
		in   []issue
		want []int
	}{
		{"empty", nil, nil},
		{"needs ready label", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, "P1")}, nil},
		{"open blocker", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 1, readyLabel)}, nil},
		{"unknown blockers fail closed", []issue{noDeps}, nil},
		{"pull requests skipped", []issue{pr}, nil},
		{"needs-triage", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, readyLabel, "needs-triage")}, nil},
		{"needs-info", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, readyLabel, "needs-info")}, nil},
		{"ready-for-human", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, readyLabel, "ready-for-human")}, nil},
		{"wontfix", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, readyLabel, "wontfix")}, nil},
		{"oldest first", []issue{
			mkIssue(2, "2026-02-01T00:00:00Z", 0, readyLabel),
			mkIssue(1, "2026-03-01T00:00:00Z", 0, readyLabel),
			mkIssue(3, "2026-01-01T00:00:00Z", 0, readyLabel),
		}, []int{3, 2, 1}},
		{"same time by number", []issue{
			mkIssue(5, "2026-01-01T00:00:00Z", 0, readyLabel),
			mkIssue(4, "2026-01-01T00:00:00Z", 0, readyLabel),
		}, []int{4, 5}},
		{"P1 then fail-closed cluster then age", []issue{
			mkIssue(1, "2026-01-01T00:00:00Z", 0, readyLabel),
			mkIssue(2, "2026-05-01T00:00:00Z", 0, readyLabel, "area:fail-closed"),
			mkIssue(3, "2026-06-01T00:00:00Z", 0, readyLabel, "P1"),
			mkIssue(4, "2026-07-01T00:00:00Z", 0, readyLabel, "P1", "area:fail-closed"),
			mkIssue(5, "2026-02-01T00:00:00Z", 0, readyLabel, "area:rule-semantics"),
		}, []int{4, 3, 2, 1, 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []int
			for _, i := range candidates(tt.in) {
				got = append(got, i.Number)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func ev(kind, actor, lbl, at string) event {
	e := event{Event: kind, CreatedAt: ts(at)}
	if actor != "" {
		e.Actor = &struct {
			Login string `json:"login"`
		}{actor}
	}
	if lbl != "" {
		e.Label = &struct {
			Name string `json:"name"`
		}{lbl}
	}
	return e
}

func TestApproved(t *testing.T) {
	labelers := []string{"MKuckert"}
	tp := func(s string) *time.Time { v := ts(s); return &v }
	ok := ev("labeled", "MKuckert", readyLabel, "2026-03-01T00:00:00Z")

	tests := []struct {
		name   string
		events []event
		edited *time.Time
		want   bool
	}{
		{"allowlisted labeler", []event{ok}, nil, true},
		{"no label event", []event{ev("labeled", "MKuckert", "bug", "2026-03-01T00:00:00Z")}, nil, false},
		{"stranger labeled", []event{ev("labeled", "mallory", readyLabel, "2026-03-01T00:00:00Z")}, nil, false},
		{"missing actor", []event{ev("labeled", "", readyLabel, "2026-03-01T00:00:00Z")}, nil, false},
		{"latest label event wins: stranger", []event{ok, ev("labeled", "mallory", readyLabel, "2026-03-02T00:00:00Z")}, nil, false},
		{"latest label event wins: owner", []event{ev("labeled", "mallory", readyLabel, "2026-02-01T00:00:00Z"), ok}, nil, true},
		{"author is irrelevant", []event{ev("labeled", "MKuckert", readyLabel, "2026-03-01T00:00:00Z")}, nil, true},
		{"edited before label", []event{ok}, tp("2026-02-01T00:00:00Z"), true},
		{"edited after label", []event{ok}, tp("2026-03-01T00:00:01Z"), false},
		{"edited same second fails closed", []event{ok}, tp("2026-03-01T00:00:00Z"), false},
		{"renamed before label", []event{ev("renamed", "mallory", "", "2026-02-01T00:00:00Z"), ok}, nil, true},
		{"renamed after label", []event{ok, ev("renamed", "MKuckert", "", "2026-03-02T00:00:00Z")}, nil, false},
		{"relabel after edit re-approves", []event{ok, ev("renamed", "x", "", "2026-03-02T00:00:00Z"),
			ev("labeled", "MKuckert", readyLabel, "2026-03-03T00:00:00Z")}, tp("2026-03-02T12:00:00Z"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := approved(tt.events, tt.edited, labelers)
			if got := reason == ""; got != tt.want {
				t.Errorf("approved = %v (%q), want %v", got, reason, tt.want)
			}
		})
	}
}

func TestLinkedBody(t *testing.T) {
	tests := []struct {
		body, want string
		changed    bool
	}{
		{"", "Closes #7\n", true},
		{"## Summary\n\nx\n\n", "## Summary\n\nx\n\nCloses #7\n", true},
		{"x\nCloses #7\n", "x\nCloses #7\n", false},
		{"x\nCloses #70\n", "x\nCloses #70\n\nCloses #7\n", true},
	}
	for _, tt := range tests {
		got, changed := linkedBody(tt.body, 7)
		if got != tt.want || changed != tt.changed {
			t.Errorf("linkedBody(%q) = %q, %v; want %q, %v", tt.body, got, changed, tt.want, tt.changed)
		}
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(" a, ,b ,"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("got %v", got)
	}
	if got := splitList(""); got != nil {
		t.Errorf("got %v", got)
	}
}
