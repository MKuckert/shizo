// Command agentloop is the host-side gate of the automated agent loop
// (docs/agents/agent-loop.md). It talks to GitHub only through `gh api` and
// fails closed: any API error means no eligible issue.
//
//	agentloop pick [--repo O/R] [--labelers a,b]  -> JSON {number,title,body}; exit 3 = nothing to do
//	agentloop link [--repo O/R] --head BRANCH N   -> append "Closes #N" to the PR; exit 3 = no PR
//	agentloop fail [--repo O/R] N MESSAGE         -> comment, swap ready-for-agent for ready-for-human
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	exitError   = 1
	exitUsage   = 2
	exitNothing = 3
	perPage     = 100
)

// ghFunc runs `gh api ARGS...` and returns stdout. Tests substitute it.
type ghFunc func(args ...string) ([]byte, error)

func ghAPI(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", append([]string{"api"}, args...)...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh api %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

var errNothing = errors.New("nothing to do")

func main() {
	os.Exit(run(os.Args[1:], ghAPI, os.Stdout, os.Stderr))
}

func run(args []string, gh ghFunc, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: agentloop pick|link|fail [flags] ...")
		return exitUsage
	}
	fs := flag.NewFlagSet("agentloop "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", "MKuckert/shizo", "GitHub repository OWNER/NAME")
	labelers := fs.String("labelers", "MKuckert", "comma-separated logins allowed to apply "+readyLabel)
	head := fs.String("head", "", "branch the agent pushed (link)")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	if strings.Count(*repo, "/") != 1 {
		fmt.Fprintf(stderr, "agentloop: --repo must be OWNER/NAME, got %q\n", *repo)
		return exitUsage
	}
	rest := fs.Args()

	var err error
	switch args[0] {
	case "pick":
		if len(rest) != 0 {
			return usage(stderr, args[0])
		}
		var picked *issue
		if picked, err = pick(gh, *repo, splitList(*labelers), stderr); err == nil {
			err = json.NewEncoder(stdout).Encode(map[string]any{
				"number": picked.Number, "title": picked.Title, "body": picked.Body,
			})
		}
	case "link":
		n, ok := issueNumber(rest, 1)
		if !ok || *head == "" {
			return usage(stderr, args[0])
		}
		err = link(gh, *repo, *head, n, stderr)
	case "fail":
		n, ok := issueNumber(rest, 2)
		if !ok {
			return usage(stderr, args[0])
		}
		err = fail(gh, *repo, n, rest[1])
	default:
		return usage(stderr, args[0])
	}
	switch {
	case errors.Is(err, errNothing):
		fmt.Fprintln(stderr, "agentloop:", err)
		return exitNothing
	case err != nil:
		fmt.Fprintln(stderr, "agentloop:", err)
		return exitError
	}
	return 0
}

func usage(w io.Writer, cmd string) int {
	fmt.Fprintf(w, "agentloop: bad arguments for %q (see docs/agents/agent-loop.md)\n", cmd)
	return exitUsage
}

func issueNumber(rest []string, want int) (int, bool) {
	if len(rest) != want {
		return 0, false
	}
	n, err := strconv.Atoi(rest[0])
	return n, err == nil && n > 0
}

// getJSON fetches one REST resource into v.
func getJSON(gh ghFunc, path string, v any) error {
	out, err := gh(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// getPages walks a list endpoint page by page (--paginate can stop early).
func getPages[T any](gh ghFunc, path string) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var items []T
		if err := getJSON(gh, fmt.Sprintf("%s&per_page=%d&page=%d", path, perPage, page), &items); err != nil {
			return nil, err
		}
		all = append(all, items...)
		if len(items) < perPage {
			return all, nil
		}
	}
}

type pull struct {
	Number int    `json:"number"`
	Body   string `json:"body"`
}

// pick runs the open-PR gate, then returns the first candidate that passes
// the prompt-injection checks.
func pick(gh ghFunc, repo string, labelers []string, log io.Writer) (*issue, error) {
	var open []pull
	if err := getJSON(gh, "repos/"+repo+"/pulls?state=open&per_page=1", &open); err != nil {
		return nil, err
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("%w: PR #%d is open", errNothing, open[0].Number)
	}
	all, err := getPages[issue](gh, "repos/"+repo+"/issues?state=open&labels="+readyLabel)
	if err != nil {
		return nil, err
	}
	for _, c := range candidates(all) {
		picked, reason, err := approve(gh, repo, c, labelers)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			fmt.Fprintf(log, "agentloop: skip #%d: %s\n", c.Number, reason)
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
func approve(gh ghFunc, repo string, c issue, labelers []string) (*issue, string, error) {
	path := fmt.Sprintf("repos/%s/issues/%d/events?", repo, c.Number)
	before, err := getPages[event](gh, path)
	if err != nil {
		return nil, "", err
	}
	snap, err := snapshot(gh, repo, c.Number)
	if err != nil {
		return nil, "", err
	}
	after, err := getPages[event](gh, path)
	if err != nil {
		return nil, "", err
	}
	if len(before) != len(after) {
		return nil, "issue changed while it was being checked", nil
	}
	if reason := approved(after, snap.LastEditedAt, labelers); reason != "" {
		return nil, reason, nil
	}
	c.Title, c.Body = snap.Title, snap.Body
	return &c, "", nil
}

type issueSnapshot struct {
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	LastEditedAt *time.Time `json:"lastEditedAt"`
}

// snapshot reads title, body and Issue.lastEditedAt (which REST does not
// expose) in one GraphQL query, so they describe the same revision.
func snapshot(gh ghFunc, repo string, n int) (*issueSnapshot, error) {
	owner, name, _ := strings.Cut(repo, "/")
	out, err := gh("graphql",
		"-f", "query=query($o:String!,$r:String!,$n:Int!){repository(owner:$o,name:$r){issue(number:$n){title body lastEditedAt}}}",
		"-f", "o="+owner, "-f", "r="+name, "-F", "n="+strconv.Itoa(n))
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

// link finds the open PR the agent opened from head and appends the issue
// link to its body.
func link(gh ghFunc, repo, head string, n int, log io.Writer) error {
	owner, _, _ := strings.Cut(repo, "/")
	var pulls []pull
	if err := getJSON(gh, fmt.Sprintf("repos/%s/pulls?state=open&head=%s:%s", repo, owner, head), &pulls); err != nil {
		return err
	}
	if len(pulls) == 0 {
		return fmt.Errorf("%w: no open PR from %s", errNothing, head)
	}
	p := pulls[0]
	body, changed := linkedBody(p.Body, n)
	if changed {
		if _, err := gh("-X", "PATCH", fmt.Sprintf("repos/%s/pulls/%d", repo, p.Number), "-f", "body="+body); err != nil {
			return err
		}
	}
	fmt.Fprintf(log, "agentloop: PR #%d links #%d\n", p.Number, n)
	return nil
}

// fail takes the issue out of the pool, then reports the failed run on it.
// The label goes first: if a later call fails, the issue is at least not
// picked again.
func fail(gh ghFunc, repo string, n int, msg string) error {
	base := fmt.Sprintf("repos/%s/issues/%d", repo, n)
	for _, args := range [][]string{
		{"-X", "DELETE", base + "/labels/" + readyLabel},
		{"-X", "POST", base + "/labels", "-f", "labels[]=ready-for-human"},
		{"-X", "POST", base + "/comments", "-f", "body=" + msg},
	} {
		if _, err := gh(args...); err != nil {
			return err
		}
	}
	return nil
}
