// Command agentloop is the host-side gate of the automated agent loop
// (docs/agents/agent-loop.md). It talks to GitHub only through `gh api` and
// fails closed: any API error means no eligible issue. tools/agent-loop.sh
// is the only caller in a run and passes every flag; there are no defaults.
//
//	agentloop pick --repo O/R --labelers a,b     -> JSON {number,title,body}; exit 3 = nothing to do
//	agentloop link --repo O/R --head BRANCH N    -> append "Closes #N" to the PR; exit 3 = no PR
//	agentloop fail --repo O/R N MESSAGE          -> swap ready-for-agent for ready-for-human, comment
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
		fmt.Fprintln(stderr, "usage: agentloop pick|link|fail --repo OWNER/NAME [flags] ...")
		return exitUsage
	}
	fs := flag.NewFlagSet("agentloop "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoFlag := fs.String("repo", "", "GitHub repository OWNER/NAME")
	labelers := fs.String("labelers", "", "comma-separated logins allowed to apply "+labelReady+" (pick)")
	head := fs.String("head", "", "branch the agent pushed (link)")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	r, ok := parseRepo(*repoFlag)
	if !ok {
		fmt.Fprintf(stderr, "agentloop: --repo must be OWNER/NAME, got %q\n", *repoFlag)
		return exitUsage
	}
	c := client{gh: gh, repo: r, log: stderr}
	rest := fs.Args()

	var err error
	switch args[0] {
	case "pick":
		allow := splitList(*labelers)
		if len(rest) != 0 || len(allow) == 0 {
			return usage(stderr, args[0])
		}
		var picked *issue
		if picked, err = c.pick(allow); err == nil {
			err = json.NewEncoder(stdout).Encode(map[string]any{
				"number": picked.Number, "title": picked.Title, "body": picked.Body,
			})
		}
	case "link":
		n, ok := issueNumber(rest, 1)
		if !ok || *head == "" {
			return usage(stderr, args[0])
		}
		err = c.link(*head, n)
	case "fail":
		n, ok := issueNumber(rest, 2)
		if !ok {
			return usage(stderr, args[0])
		}
		err = c.fail(n, rest[1])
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

// client is one repository on GitHub, reached through gh.
type client struct {
	gh   ghFunc
	repo repo
	log  io.Writer
}

// path builds a REST path below repos/OWNER/NAME.
func (c client) path(format string, a ...any) string {
	return "repos/" + c.repo.String() + fmt.Sprintf(format, a...)
}

// getJSON fetches one REST resource into v.
func (c client) getJSON(path string, v any) error {
	out, err := c.gh(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// getPages walks a list endpoint page by page (--paginate can stop early).
func getPages[T any](c client, path string) ([]T, error) {
	var all []T
	for page := 1; ; page++ {
		var items []T
		if err := c.getJSON(fmt.Sprintf("%s&per_page=%d&page=%d", path, perPage, page), &items); err != nil {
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
	Draft  bool   `json:"draft"`
	Head   struct {
		Ref string `json:"ref"`
	} `json:"head"`
}

// link finds the open PR the agent opened from head and appends the issue
// link to its body.
func (c client) link(head string, n int) error {
	var pulls []pull
	if err := c.getJSON(c.path("/pulls?state=open&head=%s:%s", c.repo.Owner, head), &pulls); err != nil {
		return err
	}
	if len(pulls) == 0 {
		return fmt.Errorf("%w: no open PR from %s", errNothing, head)
	}
	p := pulls[0]
	if body, changed := linkedBody(p.Body, n); changed {
		if _, err := c.gh("-X", "PATCH", c.path("/pulls/%d", p.Number), "-f", "body="+body); err != nil {
			return err
		}
	}
	fmt.Fprintf(c.log, "agentloop: PR #%d links #%d\n", p.Number, n)
	return nil
}

// fail takes the issue out of the pool, then reports the failed run on it.
// The label goes first: if a later call fails, the issue is at least not
// picked again.
func (c client) fail(n int, msg string) error {
	base := c.path("/issues/%d", n)
	for _, args := range [][]string{
		{"-X", "DELETE", base + "/labels/" + labelReady},
		{"-X", "POST", base + "/labels", "-f", "labels[]=" + labelReadyForHuman},
		{"-X", "POST", base + "/comments", "-f", "body=" + msg},
	} {
		if _, err := c.gh(args...); err != nil {
			return err
		}
	}
	return nil
}
