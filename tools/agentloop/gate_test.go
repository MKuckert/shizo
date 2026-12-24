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
	i.Dependencies = &dependencies{blockedBy}
	for _, l := range labels {
		i.Labels = append(i.Labels, label{l})
	}
	return i
}

func TestCandidates(t *testing.T) {
	noDeps := mkIssue(9, "2026-01-01T00:00:00Z", 0, labelReady)
	noDeps.Dependencies = nil
	pr := mkIssue(10, "2026-01-01T00:00:00Z", 0, labelReady)
	pr.PullRequest = &struct{}{}

	tests := []struct {
		name string
		in   []issue
		want []int
	}{
		{"empty", nil, nil},
		{"needs ready label", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, "P1")}, nil},
		{"open blocker", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 1, labelReady)}, nil},
		{"unknown blockers fail closed", []issue{noDeps}, nil},
		{"pull requests skipped", []issue{pr}, nil},
		{"needs-triage", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, labelReady, "needs-triage")}, nil},
		{"needs-info", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, labelReady, "needs-info")}, nil},
		{"ready-for-human", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, labelReady, "ready-for-human")}, nil},
		{"wontfix", []issue{mkIssue(1, "2026-01-01T00:00:00Z", 0, labelReady, "wontfix")}, nil},
		{"oldest first", []issue{
			mkIssue(2, "2026-02-01T00:00:00Z", 0, labelReady),
			mkIssue(1, "2026-03-01T00:00:00Z", 0, labelReady),
			mkIssue(3, "2026-01-01T00:00:00Z", 0, labelReady),
		}, []int{3, 2, 1}},
		{"same time by number", []issue{
			mkIssue(5, "2026-01-01T00:00:00Z", 0, labelReady),
			mkIssue(4, "2026-01-01T00:00:00Z", 0, labelReady),
		}, []int{4, 5}},
		{"P1 then fail-closed cluster then age", []issue{
			mkIssue(1, "2026-01-01T00:00:00Z", 0, labelReady),
			mkIssue(2, "2026-05-01T00:00:00Z", 0, labelReady, "area:fail-closed"),
			mkIssue(3, "2026-06-01T00:00:00Z", 0, labelReady, "P1"),
			mkIssue(4, "2026-07-01T00:00:00Z", 0, labelReady, "P1", "area:fail-closed"),
			mkIssue(5, "2026-02-01T00:00:00Z", 0, labelReady, "area:rule-semantics"),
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
		e.Actor = &user{actor}
	}
	if lbl != "" {
		e.Label = &label{lbl}
	}
	return e
}

func TestRejectReason(t *testing.T) {
	labelers := []string{"MKuckert"}
	tp := func(s string) *time.Time { v := ts(s); return &v }
	ok := ev("labeled", "MKuckert", labelReady, "2026-03-01T00:00:00Z")

	tests := []struct {
		name   string
		events []event
		edited *time.Time
		want   bool
	}{
		{"allowlisted labeler", []event{ok}, nil, true},
		{"no label event", []event{ev("labeled", "MKuckert", "bug", "2026-03-01T00:00:00Z")}, nil, false},
		{"stranger labeled", []event{ev("labeled", "mallory", labelReady, "2026-03-01T00:00:00Z")}, nil, false},
		{"missing actor", []event{ev("labeled", "", labelReady, "2026-03-01T00:00:00Z")}, nil, false},
		{"latest label event wins: stranger", []event{ok, ev("labeled", "mallory", labelReady, "2026-03-02T00:00:00Z")}, nil, false},
		{"latest label event wins: owner", []event{ev("labeled", "mallory", labelReady, "2026-02-01T00:00:00Z"), ok}, nil, true},
		{"author is irrelevant", []event{ev("labeled", "MKuckert", labelReady, "2026-03-01T00:00:00Z")}, nil, true},
		{"edited before label", []event{ok}, tp("2026-02-01T00:00:00Z"), true},
		{"edited after label", []event{ok}, tp("2026-03-01T00:00:01Z"), false},
		{"edited same second fails closed", []event{ok}, tp("2026-03-01T00:00:00Z"), false},
		{"renamed before label", []event{ev("renamed", "mallory", "", "2026-02-01T00:00:00Z"), ok}, nil, true},
		{"renamed after label", []event{ok, ev("renamed", "MKuckert", "", "2026-03-02T00:00:00Z")}, nil, false},
		{"relabel after edit re-approves", []event{ok, ev("renamed", "x", "", "2026-03-02T00:00:00Z"),
			ev("labeled", "MKuckert", labelReady, "2026-03-03T00:00:00Z")}, tp("2026-03-02T12:00:00Z"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := rejectReason(tt.events, tt.edited, labelers)
			if got := reason == ""; got != tt.want {
				t.Errorf("approved = %v (reason %q), want %v", got, reason, tt.want)
			}
		})
	}
}

func TestCloudApproval(t *testing.T) {
	const label1 = "2026-03-01T00:00:00Z"
	labeled := ev("labeled", "MKuckert", labelReady, label1)
	snap := func(change func(*issueSnapshot)) *issueSnapshot {
		s := &issueSnapshot{Title: "t", User: &user{"MKuckert"}, State: "open",
			Labels: []label{{"bug"}, {labelReady}}, UpdatedAt: ts(label1)}
		if change != nil {
			change(s)
		}
		return s
	}
	updated := func(at string) *issueSnapshot { return snap(func(s *issueSnapshot) { s.UpdatedAt = ts(at) }) }

	tests := []struct {
		name   string
		events []event
		snap   *issueSnapshot
		want   bool
	}{
		{"approved", []event{labeled}, snap(nil), true},
		{"updated 5s after the label", []event{labeled}, updated("2026-03-01T00:00:05Z"), true},
		{"updated 6s after the label", []event{labeled}, updated("2026-03-01T00:00:06Z"), false},
		{"text older than the label", []event{labeled}, updated("2026-02-28T23:59:59Z"), false},
		{"relabeled after a comment", []event{labeled, ev("labeled", "MKuckert", labelReady, "2026-03-02T00:00:00Z")},
			updated("2026-03-02T00:00:01Z"), true},
		{"author not on the allowlist", []event{labeled}, snap(func(s *issueSnapshot) { s.User.Login = "mallory" }), false},
		{"labeled by someone else", []event{ev("labeled", "mallory", labelReady, label1)}, snap(nil), false},
		{"renamed within the lag", []event{labeled, ev("renamed", "MKuckert", "", "2026-03-01T00:00:02Z")}, updated("2026-03-01T00:00:02Z"), false},
		{"unlabeled within the lag", []event{labeled, ev("unlabeled", "MKuckert", labelReady, "2026-03-01T00:00:03Z")},
			snap(func(s *issueSnapshot) { s.Labels = s.Labels[:1]; s.UpdatedAt = ts("2026-03-01T00:00:03Z") }), false},
		{"closed within the lag", []event{labeled}, snap(func(s *issueSnapshot) { s.State = "closed" }), false},
		{"no author", []event{labeled}, snap(func(s *issueSnapshot) { s.User = nil }), false},
		{"no title", []event{labeled}, snap(func(s *issueSnapshot) { s.Title = "" }), false},
		{"no update time", []event{labeled}, snap(func(s *issueSnapshot) { s.UpdatedAt = time.Time{} }), false},
		{"no times at all", []event{{Event: "labeled", Actor: &user{"MKuckert"}, Label: &label{labelReady}}},
			snap(func(s *issueSnapshot) { s.UpdatedAt = time.Time{} }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			labelers := []string{"MKuckert"}
			reason := rejectReason(tt.events, nil, labelers)
			if reason == "" {
				reason = cloudRejectReason(latestReadyLabel(tt.events).CreatedAt, tt.snap, labelers)
			}
			if got := reason == ""; got != tt.want {
				t.Errorf("approved = %v (reason %q), want %v", got, reason, tt.want)
			}
		})
	}
}

func TestSplitList(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"a", []string{"a"}},
		{" a, ,b ,", []string{"a", "b"}},
	}
	for _, tt := range tests {
		if got := splitList(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("splitList(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestBodyBlockers(t *testing.T) {
	tests := []struct {
		name, body string
		want       []int
	}{
		{"none", "Just a task.\nSee #4 for context.", nil},
		{"line", "Blocked by: #3, #5\n\nDo it.", []int{3, 5}},
		{"bold line, any case", "**Blocked by:** #7", []int{7}},
		{"section", "## Blocked by\n\n- #2\n- #9 (schema)\n\n## What\n- #11 not a blocker", []int{2, 9}},
		{"section ends at next heading", "## Blocked by\n- #1\n# Next\n- #2", []int{1}},
		{"blocks is not blocked by", "Blocks: #8", nil},
		{"duplicates once", "Blocked by: #3\n## Blocked by\n- #3", []int{3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bodyBlockers(tt.body); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
