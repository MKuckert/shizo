// Command graph renders open GitLab issues as a dependency graph in the style
// of git log --graph. Edges come from each issue's "Blocked by" and "Blocks"
// sections or lines; an issue is drawn above the issues blocking it.
//
// Reference implementation of the issue-graph helper (GitLab via glab). Port
// it to the chosen toolchain and tracker as described in helper-spec.md.
//
// Usage: go run graph.go [-focus N] [-color] [glab issue list filter flags...]
//
// On a terminal (or with -color) issue numbers become OSC 8 hyperlinks and
// milestone and labels are dimmed; NO_COLOR turns that off.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type issue struct {
	IID         int      `json:"iid"`
	Title       string   `json:"title"`
	Labels      []string `json:"labels"`
	Description string   `json:"description"`
	WebURL      string   `json:"web_url"`
	Milestone   *struct {
		Title string `json:"title"`
	} `json:"milestone"`
}

// gitlabRef writes a milestone or label the way GitLab references it:
// %MVP, ~"needs triage".
func gitlabRef(sigil, name string) string {
	if strings.ContainsAny(name, " \t") {
		return sigil + strconv.Quote(name)
	}
	return sigil + name
}

var (
	headingRe = regexp.MustCompile(`(?i)^#+\s*(blocked by|blocks)\s*:?\s*$`)
	lineRe    = regexp.MustCompile(`(?i)^[*_]*(blocked by|blocks)[*_]*\s*:[*_]*(.*)$`)
	itemRe    = regexp.MustCompile(`^[-*]\s*#(\d+)`)
	refRe     = regexp.MustCompile(`#(\d+)`)
)

// relations parses "## Blocked by" / "## Blocks" sections (first reference of
// each list item; prose like "None (#8 ...)" is ignored) and "Blocked by: #1,
// #2" / "Blocks: #3" lines. It returns the issues blocking this one and the
// issues this one blocks.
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

// edges maps each issue to its blockers, combining "Blocked by" declared on
// the issue itself with "Blocks" declared on other issues.
func edges(issues []issue) map[int][]int {
	blockedBy := map[int][]int{}
	for _, is := range issues {
		by, blocks := relations(is.Description)
		blockedBy[is.IID] = append(blockedBy[is.IID], by...)
		for _, b := range blocks {
			blockedBy[b] = append(blockedBy[b], is.IID)
		}
	}
	return blockedBy
}

type node struct {
	issue
	parents []int // open blockers in view
	hidden  []int // open blockers outside the view
}

// render draws the issues in shown. blockedBy holds the edges (see edges).
// open holds the iids of all open issues, so closed blockers are dropped. focus > 0 restricts the view to that issue
// and its transitive open blockers. color adds hyperlinks and dimming.
func render(shown []issue, blockedBy map[int][]int, open map[int]bool, focus int, color bool) (string, error) {
	byID := map[int]issue{}
	for _, is := range shown {
		byID[is.IID] = is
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
	var lanes []int // iid each lane is waiting for, 0 = free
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
		if color && n.WebURL != "" {
			ref = "\x1b]8;;" + n.WebURL + "\x1b\\" + ref + "\x1b]8;;\x1b\\"
		}
		text := ref + " " + n.Title
		var meta []string
		if n.Milestone != nil {
			meta = append(meta, gitlabRef("%", n.Milestone.Title))
		}
		for _, l := range n.Labels {
			meta = append(meta, gitlabRef("~", l))
		}
		if len(meta) > 0 && color {
			text += " \x1b[2m" + strings.Join(meta, " ") + "\x1b[0m"
		} else if len(meta) > 0 {
			text += " " + strings.Join(meta, " ")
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
// iid order.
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
		slices.Reverse(ids) // smallest iid pops first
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

// list fetches all open issues matching filters, page by page.
func list(filters []string) ([]issue, error) {
	const perPage = 100
	var all []issue
	for page := 1; ; page++ {
		args := append([]string{"issue", "list", "-O", "json",
			"-P", strconv.Itoa(perPage), "-p", strconv.Itoa(page)}, filters...)
		cmd := exec.Command("glab", args...)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("glab %s: %w", strings.Join(args, " "), err)
		}
		var issues []issue
		if err := json.Unmarshal(out, &issues); err != nil {
			return nil, err
		}
		all = append(all, issues...)
		if len(issues) < perPage {
			return all, nil
		}
	}
}

func main() {
	focus := 0
	stat, _ := os.Stdout.Stat()
	color := stat != nil && stat.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
	var filters []string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		if args[i] == "-color" || args[i] == "--color" {
			color = true
			continue
		}
		if args[i] != "-focus" && args[i] != "--focus" {
			filters = append(filters, args[i])
			continue
		}
		if i+1 == len(args) {
			fail(fmt.Errorf("-focus needs an issue number"))
		}
		n, err := strconv.Atoi(strings.TrimPrefix(args[i+1], "#"))
		if err != nil {
			fail(fmt.Errorf("-focus: %w", err))
		}
		focus = n
		i++
	}

	all, err := list(nil)
	if err != nil {
		fail(err)
	}
	shown := all
	if len(filters) > 0 {
		if shown, err = list(filters); err != nil {
			fail(err)
		}
	}
	open := map[int]bool{}
	for _, is := range all {
		open[is.IID] = true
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
