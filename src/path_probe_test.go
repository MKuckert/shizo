package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func probeWithReadOnlyOutside(root string) pathProbe {
	return newPathProbe(func(dir string) error {
		if !within(dir, root) {
			return syscall.EACCES
		}
		return createProbeFile(dir)
	})
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPathProbe(t *testing.T) {
	needs(t, os.Geteuid() != 0, "root bypasses file permissions")
	root := realTempDir(t)
	at := func(p string) string { return filepath.Join(root, p) }

	for _, dir := range []string{"rw/ro", "ro/dir", "ro/closed/dir", "ro/rw"} {
		if err := os.MkdirAll(at(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(at("ro/file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"ro/to-ro":        "dir",
		"ro/to-abs-ro":    at("ro/dir"),
		"ro/to-rw":        at("rw"),
		"ro/to-rw-ro":     "../rw/ro",
		"rw/to-ro":        at("ro/dir"),
		"ro/via-rw":       "../rw/to-ro",
		"ro/dangling":     "missing",
		"ro/to-dangling":  "dangling",
		"ro/dangling-sub": "dir/missing/sub",
		"ro/loop":         "loop",
		"ro/loop-a":       "loop-b",
		"ro/loop-b":       "loop-a",
		"ro/to-file":      "file",
	} {
		if err := os.Symlink(target, at(link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []struct {
		dir  string
		mode os.FileMode
	}{{"rw/ro", 0o555}, {"ro/dir", 0o555}, {"ro/closed", 0}, {"ro", 0o555}, {"", 0o555}} {
		if err := os.Chmod(at(d.dir), d.mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(at(d.dir), 0o755) })
	}

	writable := func(dir string) string { return `"` + at(dir) + `" is writable` }
	dangling := func(link string) string { return `"` + at(link) + `" is a dangling symlink` }
	loop := func(entry string) string { return `"` + at(entry) + `" leads through too many symlinks` }
	long := strings.Repeat("x", 300)

	for _, tc := range []struct{ entry, want string }{
		{"rw", writable("rw")},
		{"ro/rw", writable("ro/rw")},
		{"ro/dir", ""},
		{"ro/dir/", ""},
		{"rw/missing/bin", writable("rw")},
		{"ro/missing/bin", ""},
		{"ro/file", ""},
		{"ro/file/bin", ""},
		{"ro/closed/dir", ""},
		{"rw/ro", writable("rw")},

		{"ro/to-ro", ""},
		{"ro/to-abs-ro", ""},
		{"ro/to-ro/missing", ""},
		{"ro/to-file", ""},
		{"ro/to-rw", writable("rw")},
		{"ro/to-rw/missing", writable("rw")},
		{"ro/to-rw-ro", writable("rw")},
		{"ro/via-rw", writable("rw")},

		{"ro/dangling", dangling("ro/dangling")},
		{"ro/dangling/bin", dangling("ro/dangling")},
		{"ro/to-dangling", dangling("ro/dangling")},
		{"ro/dangling-sub", dangling("ro/dangling-sub")},
		{"ro/loop", loop("ro/loop")},
		{"ro/loop-a/bin", loop("ro/loop-a/bin")},
		{"ro/" + long, `"` + at("ro/"+long) + `" cannot be checked: lstat ` + at("ro/"+long) + ": file name too long"},
	} {
		// Not filepath.Join, which would drop the trailing slash.
		if got := probeWithReadOnlyOutside(root)(root + "/" + tc.entry); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.entry, got, tc.want)
		}
	}

	os.Chmod(at("ro/closed"), 0o755)
	filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			t.Error(err)
		}
		if strings.HasPrefix(filepath.Base(path), ".shizo-probe-") {
			t.Errorf("left behind: %s", path)
		}
		return nil
	})
}

func TestPathProbeErrors(t *testing.T) {
	dir := realTempDir(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, `"` + dir + `" is writable`},
		{syscall.EACCES, ""},
		{syscall.EPERM, ""},
		{syscall.EROFS, ""},
		{syscall.ENOENT, ""},
		{syscall.ENOTDIR, ""},
		{syscall.EEXIST, `"` + dir + `" cannot be checked: ` + syscall.EEXIST.Error()},
		{syscall.ENOSPC, `"` + dir + `" cannot be checked: ` + syscall.ENOSPC.Error()},
		{syscall.EMFILE, `"` + dir + `" cannot be checked: ` + syscall.EMFILE.Error()},
		{errors.New("odd"), `"` + dir + `" cannot be checked: odd`},
	} {
		probe := newPathProbe(func(d string) error {
			if d != dir {
				return syscall.EACCES
			}
			return tc.err
		})
		if got := probe(dir); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestPathProbeWritableRoot(t *testing.T) {
	probe := newPathProbe(func(dir string) error {
		if dir == "/" {
			return nil
		}
		return syscall.EACCES
	})
	if got := probe(realTempDir(t)); got != `"/" is writable` {
		t.Errorf("got %q", got)
	}
}

func TestPathProbeChecksEachDirectoryOnce(t *testing.T) {
	root := realTempDir(t)
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	calls := map[string]int{}
	probe := newPathProbe(func(dir string) error {
		calls[dir]++
		return syscall.EACCES
	})
	for _, entry := range []string{a, b, a} {
		if got := probe(entry); got != "" {
			t.Errorf("%s: got %q", entry, got)
		}
	}
	for _, dir := range []string{"/", root, a, b} {
		if calls[dir] != 1 {
			t.Errorf("%s checked %d times, want once", dir, calls[dir])
		}
	}
}
