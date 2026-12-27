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
		fmt.Fprintln(stderr, "usage: agentloop pick|link|fail|propose --repo OWNER/NAME [flags] ...")
		return exitUsage
	}
	fs := flag.NewFlagSet("agentloop "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoFlag := fs.String("repo", "", "GitHub repository OWNER/NAME")
	labelers := fs.String("labelers", "", "comma-separated logins allowed to apply "+labelReady+" (pick)")
	cloud := fs.Bool("cloud", false, "check approval without GraphQL, for cloud sessions (pick)")
	head := fs.String("head", "", "branch the agent pushed (link)")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	r, ok := parseRepo(*repoFlag)
	if !ok {
		fmt.Fprintf(stderr, "agentloop: --repo must be OWNER/NAME, got %q\n", *repoFlag)
		return exitUsage
	}
	c := client{gh: gh, repo: r, log: stderr, cloud: *cloud}
	rest := fs.Args()

	var err error
	switch args[0] {
	case "pick":
		allow := splitList(*labelers)
		if len(rest) != 0 || len(allow) == 0 {
			return usage(stderr, args[0])
		}
		var picked *task
		if picked, err = c.pick(allow, time.Now()); err == nil {
			err = json.NewEncoder(stdout).Encode(picked)
		}
	case "link":
		n, ok := issueNumber(rest, 1)
		if len(rest) != 0 && !ok || *head == "" {
			return usage(stderr, args[0])
		}
		err = c.link(*head, n)
	case "fail":
		n, ok := issueNumber(rest, 2)
		if !ok {
			return usage(stderr, args[0])
		}
		err = c.fail(n, rest[1])
	case "propose":
		if len(rest) != 1 {
			return usage(stderr, args[0])
		}
		err = c.propose(rest[0])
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
	fmt.Fprintf(w, "agentloop: bad arguments for %q (see docs/agents/agent-loop.md and cloud-loop.md)\n", cmd)
	return exitUsage
}

func issueNumber(rest []string, want int) (int, bool) {
	if len(rest) != want {
		return 0, false
	}
	n, err := strconv.Atoi(rest[0])
	return n, err == nil && n > 0
}

type client struct {
	gh    ghFunc
	repo  repo
	log   io.Writer
	cloud bool
}

func (c client) path(format string, a ...any) string {
	return "repos/" + c.repo.String() + fmt.Sprintf(format, a...)
}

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

func (c client) openPull(head string) (*pull, error) {
	var pulls []pull
	if err := c.getJSON(c.path("/pulls?state=open&head=%s:%s", c.repo.Owner, head), &pulls); err != nil {
		return nil, err
	}
	if len(pulls) == 0 {
		return nil, fmt.Errorf("%w: no open PR from %s", errNothing, head)
	}
	return &pulls[0], nil
}

func (c client) markIdea(n int) error {
	_, err := c.gh("-X", "POST", c.path("/issues/%d/labels", n), "-f", "labels[]="+labelIdea)
	return err
}

func (c client) link(head string, n int) error {
	p, err := c.openPull(head)
	if err != nil {
		return err
	}
	if n == 0 {
		return c.markIdea(p.Number)
	}
	if body, changed := linkedBody(p.Body, n); changed {
		if _, err := c.gh("-X", "PATCH", c.path("/pulls/%d", p.Number), "-f", "body="+body); err != nil {
			return err
		}
	}
	fmt.Fprintf(c.log, "agentloop: PR #%d links #%d\n", p.Number, n)
	return nil
}

func (c client) fail(n int, msg string) error {
	if err := c.takeOutOfPool(n); err != nil {
		return err
	}
	return c.handToHuman(n, msg)
}

func (c client) takeOutOfPool(n int) error {
	_, err := c.gh("-X", "DELETE", c.path("/issues/%d/labels/%s", n, labelReady))
	return err
}

func (c client) handToHuman(n int, msg string) error {
	if _, err := c.gh("-X", "POST", c.path("/issues/%d/labels", n), "-f", "labels[]="+labelReadyForHuman); err != nil {
		return err
	}
	_, err := c.gh("-X", "POST", c.path("/issues/%d/comments", n), "-f", "body="+msg)
	return err
}
