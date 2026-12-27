package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"
)

func (c client) pick(labelers []string, now time.Time) (*task, error) {
	open, err := getPages[pull](c, c.path("/pulls?state=open"))
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(open, pull.gates); i >= 0 {
		return nil, fmt.Errorf("%w: PR #%d is open", errNothing, open[i].Number)
	}
	all, err := getPages[issue](c, c.path("/issues?state=open&labels=%s", labelReady))
	if err != nil {
		return nil, err
	}
	for _, cand := range candidates(all) {
		picked, reason, err := c.approve(cand, labelers)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			fmt.Fprintf(c.log, "agentloop: skip #%d: %s\n", cand.Number, reason)
			continue
		}
		return &task{Number: picked.Number, Kind: "issue", Deliver: deliverPR, Title: picked.Title, Body: picked.Body}, nil
	}
	return c.idle(labelers, now)
}

// GitHub's issue events only append, so an unchanged log means no relabel or
// rename slipped in while the snapshot was taken; a body edit shows in the
// snapshot's lastEditedAt (docs/agents/agent-loop.md "Prompt injection") or, in
// a cloud session, in its updated_at (docs/agents/cloud-loop.md "Approval").
func (c client) approve(cand issue, labelers []string) (*issue, string, error) {
	path := c.path("/issues/%d/events?", cand.Number)
	before, err := getPages[event](c, path)
	if err != nil {
		return nil, "", err
	}
	snap, err := c.snapshot(cand.Number)
	if err != nil {
		return nil, "", err
	}
	after, err := getPages[event](c, path)
	if err != nil {
		return nil, "", err
	}
	if len(before) != len(after) {
		return nil, "issue changed while it was being checked", nil
	}
	if reason := snap.reject(after, labelers); reason != "" {
		return nil, reason, nil
	}
	for _, b := range bodyBlockers(snap.body) {
		if b == cand.Number {
			continue
		}
		var blocker struct {
			State string `json:"state"`
		}
		if err := c.getJSON(c.path("/issues/%d", b), &blocker); err != nil {
			return nil, "", err
		}
		if blocker.State != "closed" {
			return nil, fmt.Sprintf("blocked by #%d (issue body)", b), nil
		}
	}
	cand.Title, cand.Body = snap.title, snap.body
	return &cand, "", nil
}

type issueSnapshot struct {
	title, body string
	reject      func(events []event, labelers []string) string
}

// REST does not expose Issue.lastEditedAt, and cloud sessions refuse GraphQL.
func (c client) snapshot(n int) (*issueSnapshot, error) {
	if c.cloud {
		var i restIssue
		if err := c.getJSON(c.path("/issues/%d", n), &i); err != nil {
			return nil, err
		}
		return &issueSnapshot{i.Title, i.Body, func(events []event, labelers []string) string {
			return cloudRejectReason(events, i, labelers)
		}}, nil
	}
	out, err := c.gh("graphql",
		"-f", "query=query($o:String!,$r:String!,$n:Int!){repository(owner:$o,name:$r){issue(number:$n){title body lastEditedAt}}}",
		"-f", "o="+c.repo.Owner, "-f", "r="+c.repo.Name, "-F", "n="+strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data *struct {
			Repository *struct {
				Issue *struct {
					Title        string     `json:"title"`
					Body         string     `json:"body"`
					LastEditedAt *time.Time `json:"lastEditedAt"`
				} `json:"issue"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("decode snapshot of #%d: %w", n, err)
	}
	if resp.Data == nil || resp.Data.Repository == nil || resp.Data.Repository.Issue == nil {
		return nil, fmt.Errorf("snapshot of #%d: issue not in GraphQL response", n)
	}
	i := resp.Data.Repository.Issue
	return &issueSnapshot{i.Title, i.Body, func(events []event, labelers []string) string {
		return rejectReason(events, i.LastEditedAt, labelers)
	}}, nil
}
