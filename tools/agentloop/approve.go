package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Issue approval: which text reaches the agent (docs/agents/agent-loop.md).
// This file fetches; the pure checks are in gate.go.

// pick runs the open-PR gate, then returns the first candidate that passes
// the prompt-injection and blocker checks.
func (c client) pick(labelers []string) (*issue, error) {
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
		return picked, nil
	}
	return nil, fmt.Errorf("%w: no eligible issue", errNothing)
}

// approve binds approval to one content revision: title, body and
// lastEditedAt come from a single GraphQL snapshot, taken between two reads
// of the event log. Events only append, so an unchanged log means no
// relabel or rename slipped in while the snapshot was taken; a body edit
// shows in the snapshot's lastEditedAt. The listing's text is never used.
// Blockers named in the approved body must be closed too.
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
	if reason := rejectReason(after, snap.LastEditedAt, labelers); reason != "" {
		return nil, reason, nil
	}
	for _, b := range bodyBlockers(snap.Body) {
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
	cand.Title, cand.Body = snap.Title, snap.Body
	return &cand, "", nil
}

type issueSnapshot struct {
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	LastEditedAt *time.Time `json:"lastEditedAt"`
}

// snapshot reads title, body and Issue.lastEditedAt (which REST does not
// expose) in one GraphQL query, so they describe the same revision.
func (c client) snapshot(n int) (*issueSnapshot, error) {
	out, err := c.gh("graphql",
		"-f", "query=query($o:String!,$r:String!,$n:Int!){repository(owner:$o,name:$r){issue(number:$n){title body lastEditedAt}}}",
		"-f", "o="+c.repo.Owner, "-f", "r="+c.repo.Name, "-F", "n="+strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data *struct {
			Repository *struct {
				Issue *issueSnapshot `json:"issue"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("decode snapshot of #%d: %w", n, err)
	}
	if resp.Data == nil || resp.Data.Repository == nil || resp.Data.Repository.Issue == nil {
		return nil, fmt.Errorf("snapshot of #%d: issue not in GraphQL response", n)
	}
	return resp.Data.Repository.Issue, nil
}
