// Command mutants plants small bugs in packages, one at a time, and lists those
// their own tests do not notice (docs/tooling/CI.md "Mutation testing").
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

	usage       = "usage: mutants DIR|FILE..."
	testTimeout = 30 * time.Second
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mutants:", err)
		os.Exit(1)
	}
}

func run(paths []string, w io.Writer) error {
	var dirs []string
	only := map[string][]string{}
	for _, path := range paths {
		dir := filepath.Clean(path)
		if filepath.Ext(path) == ".go" {
			dir = filepath.Dir(path)
			only[dir] = append(only[dir], filepath.Base(path))
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for i, dir := range dirs {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "## %s\n\n", dir)
		if err := runPackage(dir, only[dir], w); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
	}
	return nil
}

func runPackage(dir string, only []string, w io.Writer) error {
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

	survived, errs := make([]bool, len(mutants)), make([]error, len(mutants))
	parallelFor(len(mutants), func(i int) {
		survived[i], errs[i] = s.survives(mutants[i].id, covering[mutants[i].id])
	})
	if err := errors.Join(errs...); err != nil {
		return err
	}
	report(w, mutants, survived, covering)
	return nil
}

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

var errNotStarted = errors.New("cannot start the tests")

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
	out, err := cmd.CombinedOutput()
	if cmd.Process == nil {
		return nil, fmt.Errorf("%w: %w", errNotStarted, err)
	}
	return out, err
}

func (s *suite) coverage() (map[int][]string, error) {
	list := exec.Command(s.bin, "-test.list", "^(Test|Fuzz|Example)")
	list.Dir = s.dir
	out, err := list.Output()
	if err != nil {
		return nil, err
	}
	names := strings.Fields(string(out))
	took := make([]time.Duration, len(names))
	hits := make([][]string, len(names))
	errs := make([]error, len(names))
	parallelFor(len(names), func(i int) {
		file := filepath.Join(s.tmp, "hits-"+names[i])
		start := time.Now()
		_, err := s.test("^"+names[i]+"$", envHits+"="+file)
		took[i] = time.Since(start)
		if err != nil {
			errs[i] = s.passesAlone(names[i])
		}
		data, err := os.ReadFile(file)
		hits[i], errs[i] = strings.Fields(string(data)), errors.Join(errs[i], err)
	})
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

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
	return covering, nil
}

func (s *suite) passesAlone(name string) error {
	if out, err := s.test("^" + name + "$"); err != nil {
		return fmt.Errorf("%s must also pass on its own: %w\n%s", name, err, out)
	}
	return nil
}

func (s *suite) survives(id int, tests []string) (bool, error) {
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
		if _, err := s.test("^("+strings.Join(group, "|")+")$", fmt.Sprintf("%s=%d", envMutant, id)); errors.Is(err, errNotStarted) {
			return false, err
		} else if err != nil {
			return false, nil
		}
	}
	return true, nil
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

func parallelFor(n int, f func(i int)) {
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
