// Command mutants plants small bugs in a package, one at a time, and lists those
// its tests do not notice (docs/tooling/CI.md "Mutation testing").
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	envMutant = "SHIZO_MUTANT"
	envHits   = "SHIZO_MUTANT_HITS"

	usage       = "usage: mutants DIR [FILE...]"
	testTimeout = 30 * time.Second
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mutants:", err)
		os.Exit(1)
	}
}

// run tests the bugs in the package at dir, or only those in the named files.
func run(dir string, only []string, w io.Writer) error {
	tmp, err := os.MkdirTemp("", "mutants-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	mutants, overlay, err := plantPackage(dir, tmp, only)
	if err != nil {
		return err
	}
	bin := filepath.Join(tmp, "tests")
	compile := exec.Command("go", "test", "-c", "-vet=off", "-overlay", overlay, "-o", bin, ".")
	compile.Dir = dir
	if out, err := compile.CombinedOutput(); err != nil {
		return fmt.Errorf("compile: %w\n%s", err, out)
	}

	s := &suite{bin: bin, dir: dir, tmp: tmp, slow: map[string]bool{}}
	if out, err := s.test("."); err != nil {
		return fmt.Errorf("the tests must pass before bugs are planted: %w\n%s", err, out)
	}
	covering, err := s.coverage()
	if err != nil {
		return err
	}

	survived := make([]bool, len(mutants))
	each(len(mutants), func(i int) {
		survived[i] = s.survives(mutants[i].id, covering[mutants[i].id])
	})
	report(w, mutants, survived, covering)
	return nil
}

// plantPackage writes the changed files to tmp and returns the overlay that puts
// them in place of the originals at compile time.
func plantPackage(dir, tmp string, only []string) (mutants []mutant, overlay string, err error) {
	pkg, err := build.ImportDir(dir, 0)
	if err != nil {
		return nil, "", err
	}
	for _, name := range only {
		if !slices.Contains(pkg.GoFiles, name) {
			return nil, "", fmt.Errorf("no file %s in %s", name, dir)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	replace := map[string]string{}
	put := func(name string, content []byte) error {
		to := filepath.Join(tmp, name)
		replace[filepath.Join(abs, name)] = to
		return os.WriteFile(to, content, 0o600)
	}
	for _, name := range pkg.GoFiles {
		if len(only) > 0 && !slices.Contains(only, name) {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, "", err
		}
		out, found, err := plant(name, src, len(mutants)+1)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", name, err)
		}
		mutants = append(mutants, found...)
		if err := put(name, out); err != nil {
			return nil, "", err
		}
	}
	if err := put("planted_runtime.go", fmt.Appendf(nil, plantedRuntime, pkg.Name)); err != nil {
		return nil, "", err
	}
	data, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return nil, "", err
	}
	overlay = filepath.Join(tmp, "overlay.json")
	return mutants, overlay, os.WriteFile(overlay, data, 0o600)
}

type suite struct {
	bin, dir, tmp string
	slow          map[string]bool
}

func (s *suite) test(pattern string, env ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*testTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.bin, "-test.failfast", "-test.run", pattern, "-test.timeout", testTimeout.String())
	cmd.Dir = s.dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = time.Second // a child of a stopped test may keep the output open
	return cmd.CombinedOutput()
}

// coverage maps each mutant to the tests that reach it, and notes the slow tests.
// A test may fail here, because recording costs memory.
func (s *suite) coverage() (map[int][]string, error) {
	list := exec.Command(s.bin, "-test.list", "^Test")
	list.Dir = s.dir
	out, err := list.Output()
	if err != nil {
		return nil, err
	}
	names := strings.Fields(string(out))
	took := make([]time.Duration, len(names))
	hits := make([][]string, len(names))
	errs := make([]error, len(names))
	each(len(names), func(i int) {
		file := filepath.Join(s.tmp, "hits-"+names[i])
		start := time.Now()
		s.test("^"+names[i]+"$", envHits+"="+file)
		took[i] = time.Since(start)
		data, err := os.ReadFile(file)
		hits[i], errs[i] = strings.Fields(string(data)), err
	})

	covering := map[int][]string{}
	for i, name := range names {
		s.slow[name] = took[i] >= time.Second
		for _, hit := range hits[i] {
			id, err := strconv.Atoi(hit)
			if err != nil {
				return nil, err
			}
			covering[id] = append(covering[id], name)
		}
	}
	return covering, errors.Join(errs...)
}

// survives runs the slow tests last, since one failure is enough.
func (s *suite) survives(id int, tests []string) bool {
	var fast, slow []string
	for _, t := range tests {
		if s.slow[t] {
			slow = append(slow, t)
		} else {
			fast = append(fast, t)
		}
	}
	for _, group := range [][]string{fast, slow} {
		if len(group) == 0 {
			continue
		}
		if _, err := s.test("^("+strings.Join(group, "|")+")$", fmt.Sprintf("%s=%d", envMutant, id)); err != nil {
			return false
		}
	}
	return true
}

func report(w io.Writer, mutants []mutant, survived []bool, covering map[int][]string) {
	left := 0
	for _, s := range survived {
		if s {
			left++
		}
	}
	fmt.Fprintf(w, "The tests notice %d of %d planted bugs. They miss %d:\n", len(mutants)-left, len(mutants), left)
	file := ""
	for i, m := range mutants {
		if !survived[i] {
			continue
		}
		if m.file != file {
			file = m.file
			fmt.Fprintf(w, "\n### %s\n\n", file)
		}
		note := ""
		if len(covering[m.id]) == 0 {
			note = " (no test runs this)"
		}
		fmt.Fprintf(w, "- line %d, %s: ``%s``%s\n", m.line, m.fn, m.change, note)
	}
}

// each calls f for 0 to n-1, as many at a time as there are processors.
func each(n int, f func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			f(i)
		})
	}
	wg.Wait()
}
