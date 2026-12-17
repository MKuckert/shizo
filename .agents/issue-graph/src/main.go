// Command issue-graph renders open GitHub issues as a dependency graph in the
// style of git log --graph; an issue is drawn above the issues blocking it.
// Edges come from GitHub's native issue dependencies (blockedBy/blocking) and
// from "Blocked by"/"Blocks" sections or lines in issue bodies.
//
// Port of the issue-graph reference implementation (helper spec version 1).
//
// Usage: go -C .agents/issue-graph/src run . [--focus N] [--color] [--stdin]
// [gh issue list filter flags...]
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type issue struct {
	ID          int
	Title       string
	URL         string
	Milestone   string
	Labels      []string
	Description string
	BlockedBy   []int
	Blocks      []int
}

var (
	headingRe = regexp.MustCompile(`(?i)^#+\s*(blocked by|blocks)\s*:?\s*$`)
	lineRe    = regexp.MustCompile(`(?i)^[*_]*(blocked by|blocks)[*_]*\s*:[*_]*(.*)$`)
	itemRe    = regexp.MustCompile(`^[-*]\s*#(\d+)`)
	refRe     = regexp.MustCompile(`#(\d+)`)
)

// relations parses "## Blocked by" / "## Blocks" sections (first reference of
// each list item) and "Blocked by: #1, #2" / "Blocks: #3" lines.
func relations(desc string) (blockedBy, blocks []int) {
	var section *[]int
	target := func(kind string) *[]int {
		if strings.EqualFold(kind, "blocks") {
			return &blocks
		}
		return &blockedBy
	}
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case headingRe.MatchString(line):
			section = target(headingRe.FindStringSubmatch(line)[1])
		case strings.HasPrefix(line, "#"):
			section = nil
		case section != nil:
			if m := itemRe.FindStringSubmatch(line); m != nil {
				id, _ := strconv.Atoi(m[1])
				*section = append(*section, id)
			}
		default:
			if m := lineRe.FindStringSubmatch(line); m != nil {
				t := target(m[1])
				for _, r := range refRe.FindAllStringSubmatch(m[2], -1) {
					id, _ := strconv.Atoi(r[1])
					*t = append(*t, id)
				}
			}
		}
	}
	return blockedBy, blocks
}

// edges maps each issue to its blockers, combining native relations and the
// description convention, from both the blocked and the blocking side.
func edges(issues []issue) map[int][]int {
	blockedBy := map[int][]int{}
	for _, is := range issues {
		by, blocks := relations(is.Description)
		blockedBy[is.ID] = append(blockedBy[is.ID], is.BlockedBy...)
		blockedBy[is.ID] = append(blockedBy[is.ID], by...)
		for _, b := range append(slices.Clone(is.Blocks), blocks...) {
			blockedBy[b] = append(blockedBy[b], is.ID)
		}
	}
	return blockedBy
}

type node struct {
	issue
	parents []int // open blockers in view
	hidden  []int // open blockers outside the view
}

// render draws the issues in shown. open holds all open issue numbers, so
// closed blockers are dropped. focus > 0 restricts the view to that issue and
// its transitive open blockers. color adds hyperlinks and dimming.
func render(shown []issue, blockedBy map[int][]int, open map[int]bool, focus int, color bool) (string, error) {
	byID := map[int]issue{}
	for _, is := range shown {
		byID[is.ID] = is
	}
	if focus > 0 {
		if _, ok := byID[focus]; !ok {
			return "", fmt.Errorf("issue #%d is not open or not in the filtered view", focus)
		}
		keep := map[int]issue{}
		queue := []int{focus}
		for len(queue) > 0 {
			id := queue[0]
			queue = queue[1:]
			is, ok := byID[id]
			if _, seen := keep[id]; seen || !ok {
				continue
			}
			keep[id] = is
			queue = append(queue, blockedBy[id]...)
		}
		byID = keep
	}

	nodes := map[int]*node{}
	for id, is := range byID {
		n := &node{issue: is}
		for _, b := range blockedBy[id] {
			_, inView := byID[b]
			switch {
			case b == id || !open[b] || slices.Contains(n.parents, b) || slices.Contains(n.hidden, b):
			case inView:
				n.parents = append(n.parents, b)
			default:
				n.hidden = append(n.hidden, b)
			}
		}
		slices.Sort(n.parents)
		nodes[id] = n
	}

	order := topoOrder(nodes)
	pos := map[int]int{}
	for i, id := range order {
		pos[id] = i
	}

	var graphs, texts []string
	var lanes []int // issue each lane is waiting for, 0 = free
	for i, id := range order {
		n := nodes[id]

		c := slices.Index(lanes, id)
		if c < 0 {
			c = slices.Index(lanes, 0)
			if c < 0 {
				c = len(lanes)
				lanes = append(lanes, 0)
			}
		}
		before := slices.Clone(lanes)
		merge := map[int]bool{}
		for j := c + 1; j < len(lanes); j++ {
			if lanes[j] == id {
				merge[j], lanes[j] = true, 0
			}
		}

		var drawn, cycle []int
		for _, p := range n.parents {
			if pos[p] > i {
				drawn = append(drawn, p)
			} else {
				cycle = append(cycle, p)
			}
		}
		lanes[c] = 0
		branch := map[int]bool{}
		for k, p := range drawn {
			if k == 0 {
				lanes[c] = p
				continue
			}
			j := c + 1
			for j < len(lanes) && lanes[j] != 0 {
				j++
			}
			if j == len(lanes) {
				lanes = append(lanes, 0)
				before = append(before, 0)
			}
			lanes[j], branch[j] = p, true
		}

		right := c
		for j := range lanes {
			if merge[j] || branch[j] {
				right = max(right, j)
			}
		}
		var g strings.Builder
		for j := range lanes {
			switch {
			case j == c && id == focus:
				g.WriteString("◉")
			case j == c && len(n.parents)+len(n.hidden) == 0:
				g.WriteString("∙")
			case j == c:
				g.WriteString("●")
			case merge[j] && branch[j] && j == right:
				g.WriteString("┤")
			case merge[j] && branch[j]:
				g.WriteString("┼")
			case merge[j] && j == right:
				g.WriteString("╯")
			case merge[j]:
				g.WriteString("┴")
			case branch[j] && j == right:
				g.WriteString("╮")
			case branch[j]:
				g.WriteString("┬")
			case before[j] != 0:
				g.WriteString("│")
			case j > c && j < right:
				g.WriteString("─")
			default:
				g.WriteString(" ")
			}
			if j >= c && j < right {
				g.WriteString("─")
			} else {
				g.WriteString(" ")
			}
		}
		for len(lanes) > 0 && lanes[len(lanes)-1] == 0 {
			lanes = lanes[:len(lanes)-1]
		}

		ref := fmt.Sprintf("#%d", id)
		if color && n.URL != "" {
			ref = "\x1b]8;;" + n.URL + "\x1b\\" + ref + "\x1b]8;;\x1b\\"
		}
		text := ref + " " + n.Title
		// GitHub notation: plain names; milestone first, then labels, in brackets.
		var meta []string
		if n.Milestone != "" {
			meta = append(meta, "milestone: "+n.Milestone)
		}
		meta = append(meta, n.Labels...)
		if len(meta) > 0 {
			m := "[" + strings.Join(meta, ", ") + "]"
			if color {
				m = "\x1b[2m" + m + "\x1b[0m"
			}
			text += " " + m
		}
		for _, h := range n.hidden {
			text += fmt.Sprintf(" ⧗ #%d", h)
		}
		for _, p := range cycle {
			text += fmt.Sprintf(" ↺ #%d", p)
		}
		graphs = append(graphs, strings.TrimRight(g.String(), " "))
		texts = append(texts, text)
	}

	width := 0
	for _, g := range graphs {
		width = max(width, utf8.RuneCountInString(g))
	}
	var out strings.Builder
	for k, g := range graphs {
		fmt.Fprintf(&out, "%s%s %s\n", g, strings.Repeat(" ", width-utf8.RuneCountInString(g)), texts[k])
	}
	return out.String(), nil
}

// topoOrder emits every issue before its blockers, depth-first so chains stay
// together and unrelated issues last; issues left over by a cycle follow in
// number order.
func topoOrder(nodes map[int]*node) []int {
	dependents := map[int]int{}
	for _, n := range nodes {
		for _, p := range n.parents {
			dependents[p]++
		}
	}
	var stack []int
	push := func(ids []int) {
		slices.Sort(ids)
		slices.Reverse(ids) // smallest number pops first
		stack = append(stack, ids...)
	}
	var roots, isolated []int
	for id, n := range nodes {
		switch {
		case dependents[id] == 0 && len(n.parents) == 0:
			isolated = append(isolated, id)
		case dependents[id] == 0:
			roots = append(roots, id)
		}
	}
	push(isolated) // popped last, below the graph
	push(roots)

	var order []int
	done := map[int]bool{}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		order = append(order, id)
		done[id] = true
		var ready []int
		for _, p := range nodes[id].parents {
			if dependents[p]--; dependents[p] == 0 {
				ready = append(ready, p)
			}
		}
		push(ready)
	}
	var rest []int
	for id := range nodes {
		if !done[id] {
			rest = append(rest, id)
		}
	}
	slices.Sort(rest)
	return append(order, rest...)
}

type ghRefs struct {
	Nodes []struct {
		Number int `json:"number"`
	} `json:"nodes"`
}

func (r ghRefs) numbers() []int {
	var ids []int
	for _, n := range r.Nodes {
		ids = append(ids, n.Number)
	}
	return ids
}

type ghIssue struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Body      string `json:"body"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	BlockedBy ghRefs `json:"blockedBy"`
	Blocking  ghRefs `json:"blocking"`
}

// list fetches all open issues matching filters; gh paginates up to --limit.
func list(filters []string) ([]issue, error) {
	args := append([]string{"issue", "list", "--state", "open", "--limit", "100000",
		"--json", "number,title,url,body,milestone,labels,blockedBy,blocking"}, filters...)
	cmd := exec.Command("gh", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w", strings.Join(args, " "), err)
	}
	var raw []ghIssue
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, err
	}
	var all []issue
	for _, r := range raw {
		is := issue{ID: r.Number, Title: r.Title, URL: r.URL, Description: r.Body,
			BlockedBy: r.BlockedBy.numbers(), Blocks: r.Blocking.numbers()}
		if r.Milestone != nil {
			is.Milestone = r.Milestone.Title
		}
		for _, l := range r.Labels {
			is.Labels = append(is.Labels, l.Name)
		}
		all = append(all, is)
	}
	return all, nil
}

// stdinIssue is the spec's --stdin format (string IDs).
type stdinIssue struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Milestone   string   `json:"milestone"`
	Labels      []string `json:"labels"`
	Description string   `json:"description"`
	BlockedBy   []string `json:"blockedBy"`
	Blocks      []string `json:"blocks"`
}

func atoi(s string) (int, error) { return strconv.Atoi(strings.TrimPrefix(s, "#")) }

func fromStdin(r io.Reader) (open, shown []issue, err error) {
	var in struct {
		Open  []stdinIssue  `json:"open"`
		Shown *[]stdinIssue `json:"shown"`
	}
	if err := json.NewDecoder(r).Decode(&in); err != nil {
		return nil, nil, err
	}
	conv := func(src []stdinIssue) ([]issue, error) {
		var out []issue
		for _, s := range src {
			id, err := atoi(s.ID)
			if err != nil {
				return nil, fmt.Errorf("id %q: %w", s.ID, err)
			}
			is := issue{ID: id, Title: s.Title, URL: s.URL, Milestone: s.Milestone,
				Labels: s.Labels, Description: s.Description}
			for _, b := range s.BlockedBy {
				n, err := atoi(b)
				if err != nil {
					return nil, err
				}
				is.BlockedBy = append(is.BlockedBy, n)
			}
			for _, b := range s.Blocks {
				n, err := atoi(b)
				if err != nil {
					return nil, err
				}
				is.Blocks = append(is.Blocks, n)
			}
			out = append(out, is)
		}
		return out, nil
	}
	if open, err = conv(in.Open); err != nil {
		return nil, nil, err
	}
	shown = open
	if in.Shown != nil {
		if shown, err = conv(*in.Shown); err != nil {
			return nil, nil, err
		}
	}
	return open, shown, nil
}

func main() {
	focus := 0
	stat, _ := os.Stdout.Stat()
	color := stat != nil && stat.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
	stdin := false
	var filters []string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-color", "--color":
			color = true
		case "--stdin":
			stdin = true
		case "-focus", "--focus":
			if i+1 == len(args) {
				fail(fmt.Errorf("--focus needs an issue number"))
			}
			n, err := atoi(args[i+1])
			if err != nil {
				fail(fmt.Errorf("--focus: %w", err))
			}
			focus = n
			i++
		default:
			filters = append(filters, args[i])
		}
	}

	var all, shown []issue
	var err error
	if stdin {
		all, shown, err = fromStdin(os.Stdin)
	} else if all, err = list(nil); err == nil {
		shown = all
		if len(filters) > 0 {
			shown, err = list(filters)
		}
	}
	if err != nil {
		fail(err)
	}
	open := map[int]bool{}
	for _, is := range all {
		open[is.ID] = true
	}
	out, err := render(shown, edges(append(all, shown...)), open, focus, color)
	if err != nil {
		fail(err)
	}
	fmt.Print(out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "issue-graph:", err)
	os.Exit(1)
}
