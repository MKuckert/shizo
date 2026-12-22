// Command riskareas shows which changes of a branch touch the risk areas
// mapped in .github/risk-areas (docs/tooling/RISK-AREAS.md). It reads both
// revisions as git objects and never runs or checks out the head.
//
//	riskareas -base origin/main              -> markdown report on stdout
//	riskareas -base origin/main -html F      -> focused diff viewer
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const specPath = ".github/risk-areas"

func main() { os.Exit(run(os.Args[1:], ".", os.Stdout, os.Stderr)) }

func run(args []string, dir string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("riskareas", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "origin/main", "revision the branch will merge into")
	head := fs.String("head", "HEAD", "revision to inspect")
	pr := fs.String("pr", "", "pull request URL, for links into its diff")
	mdFile := fs.String("md", "", "write the markdown report here instead of stdout")
	htmlFile := fs.String("html", "", "write the viewer here")
	annotate := fs.Bool("annotate", false, "print GitHub workflow annotations on stdout (use with -md)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	r, err := inspect(repoDir(dir), *base, *head)
	if err != nil {
		fmt.Fprintf(stderr, "riskareas: %v\n", err)
		return 1
	}
	r.PR = strings.TrimSuffix(*pr, "/")

	var page strings.Builder
	if *htmlFile != "" {
		if err = r.html(&page); err == nil {
			err = os.WriteFile(*htmlFile, []byte(page.String()), 0o644)
		}
	}
	switch {
	case err != nil:
	case *mdFile != "":
		err = os.WriteFile(*mdFile, []byte(r.markdown()), 0o644)
	case *htmlFile == "" && !*annotate:
		fmt.Fprint(stdout, r.markdown())
	}
	if err != nil {
		fmt.Fprintf(stderr, "riskareas: %v\n", err)
		return 1
	}
	if *annotate {
		fmt.Fprint(stdout, r.annotations())
	}
	return 0
}

type repoDir string

// git runs one git command. Paths are literal, and the user's diff settings
// cannot change the output the parser reads.
func (d repoDir) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = string(d)
	cmd.Env = append(os.Environ(), "GIT_LITERAL_PATHSPECS=1", "GIT_DIFF_OPTS=")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = errors.New(strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}

func inspect(d repoDir, base, head string) (*report, error) {
	revs := make([]string, 2)
	for i, rev := range []string{base, head} {
		out, err := d.git("rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rev, err)
		}
		revs[i] = strings.TrimSpace(out)
	}
	out, err := d.git("merge-base", revs[0], revs[1])
	if err != nil {
		return nil, fmt.Errorf("no common ancestor of %s and %s: %w", base, head, err)
	}
	mergeBase := strings.TrimSpace(out)

	r := &report{Base: base, Head: revs[1]}
	if r.Areas, r.Warnings, err = loadSpecs(d, revs[0], revs[1]); err != nil {
		return nil, err
	}
	if r.changes, err = loadChanges(d, mergeBase, revs[1]); err != nil {
		return nil, err
	}
	r.Findings = detect(r.Areas, r.changes)
	return r, nil
}

// loadSpecs unions the map of the base branch with the head's. A broken base
// map is an error; a broken head map is only a warning, since the base map
// still applies in full.
func loadSpecs(d repoDir, base, head string) ([]*area, []string, error) {
	var specs [][]*area
	var warnings []string
	for _, rev := range []string{base, head} {
		listed, err := d.git("ls-tree", "--name-only", rev, "--", specPath)
		if err != nil {
			return nil, nil, err
		}
		if listed == "" {
			continue
		}
		text, err := d.git("show", rev+":"+specPath)
		if err != nil {
			return nil, nil, err
		}
		spec, err := parseSpec(text)
		if err != nil {
			err = fmt.Errorf("%s at %.8s: %w", specPath, rev, err)
			if rev == base || len(specs) == 0 {
				return nil, nil, err
			}
			warnings = append(warnings, err.Error()+" (the base branch's map still applies)")
			continue
		}
		specs = append(specs, spec)
	}
	areas := mergeSpecs(specs...)
	if len(areas) == 0 {
		return nil, nil, errors.New("no areas in " + specPath + " on either side")
	}
	return areas, warnings, nil
}

func loadChanges(d repoDir, from, to string) ([]change, error) {
	raw, err := d.git("diff", "--raw", "-z", "-M", "--no-abbrev", "--ignore-submodules=none", from, to)
	if err != nil {
		return nil, err
	}
	changes, err := parseRaw(raw)
	if err != nil {
		return nil, err
	}
	for i := range changes {
		c := &changes[i]
		args := []string{"diff", "-M", "-U3", "--inter-hunk-context=0", "--no-color", "--no-ext-diff", "--no-textconv",
			// --text: a -diff attribute must not hide a file as binary.
			"--text", "--ignore-submodules=none", from, to, "--"}
		for _, p := range []string{c.Old, c.New} {
			if p != "" {
				args = append(args, p)
			}
		}
		patch, err := d.git(args...)
		if err != nil {
			return nil, err
		}
		if c.Hunks, err = parsePatch(patch); err != nil {
			return nil, fmt.Errorf("%s: %w", c.Path(), err)
		}
		if strings.HasSuffix(c.Old, ".go") {
			if c.oldSrc, err = d.git("show", from+":"+c.Old); err != nil {
				return nil, err
			}
		}
		if strings.HasSuffix(c.New, ".go") {
			if c.newSrc, err = d.git("show", to+":"+c.New); err != nil {
				return nil, err
			}
		}
	}
	return changes, nil
}

// parseRaw reads `git diff --raw -z`: ":MODE MODE SHA SHA STATUS" NUL path NUL,
// with a second path for renames.
func parseRaw(raw string) ([]change, error) {
	var out []change
	f := strings.Split(raw, "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(meta) != 5 {
			return nil, fmt.Errorf("unexpected git diff --raw record %q", f[i])
		}
		c := change{Old: f[i+1], New: f[i+1]}
		switch meta[4][0] {
		case 'A':
			c.Old = ""
			c.Notes = append(c.Notes, "new file")
		case 'D':
			c.New = ""
			c.Notes = append(c.Notes, "file deleted")
		case 'R', 'C':
			if i+2 >= len(f) {
				return nil, errors.New("truncated rename in git diff --raw")
			}
			i++
			c.New = f[i+1]
			c.Notes = append(c.Notes, "renamed from "+c.Old)
		}
		if c.Old != "" && c.New != "" && meta[0] != meta[1] {
			c.Notes = append(c.Notes, "mode "+meta[0]+" → "+meta[1])
		}
		out = append(out, c)
	}
	return out, nil
}

// parsePatch reads the hunks of a one-file patch. The header's counts decide
// where a hunk ends, so content that looks like a header stays content.
func parsePatch(patch string) ([]hunk, error) {
	var out []hunk
	lines := strings.Split(strings.TrimSuffix(patch, "\n"), "\n")
	for i := 0; i < len(lines); {
		if !strings.HasPrefix(lines[i], "@@ -") {
			i++
			continue
		}
		h := hunk{Header: lines[i]}
		f := strings.Fields(lines[i])
		if len(f) < 4 {
			return nil, fmt.Errorf("bad hunk header %q", lines[i])
		}
		oldNo, oldLeft, err1 := parseRange(f[1])
		newNo, newLeft, err2 := parseRange(f[2])
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		for i++; i < len(lines) && (oldLeft > 0 || newLeft > 0 || strings.HasPrefix(lines[i], `\`)); i++ {
			if lines[i] == "" {
				return nil, errors.New("truncated hunk")
			}
			l := line{Kind: lines[i][0], Text: lines[i][1:]}
			if l.Kind == ' ' || l.Kind == '-' {
				l.Old, oldNo, oldLeft = oldNo, oldNo+1, oldLeft-1
			}
			if l.Kind == ' ' || l.Kind == '+' {
				l.New, newNo, newLeft = newNo, newNo+1, newLeft-1
			}
			h.Lines = append(h.Lines, l)
		}
		if oldLeft != 0 || newLeft != 0 {
			return nil, errors.New("truncated hunk")
		}
		out = append(out, h)
	}
	return out, nil
}

// parseRange reads "-12,3" or "+12" (count 1).
func parseRange(s string) (start, count int, err error) {
	from, n, ok := strings.Cut(s[1:], ",")
	if start, err = strconv.Atoi(from); err != nil {
		return
	}
	count = 1
	if ok {
		count, err = strconv.Atoi(n)
	}
	return
}
