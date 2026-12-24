package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxSymlinks = 40

type pathProbe func(entry string) (change string)

func newPathProbe(create func(dir string) error) pathProbe {
	seen := map[string]string{}
	return func(entry string) string {
		return firstChangeOnWay(entry, func(dir string) string {
			change, ok := seen[dir]
			if !ok {
				change = dirChange(dir, create(dir))
				seen[dir] = change
			}
			return change
		})
	}
}

// Follows symlinks one by one, as the kernel does (docs/EVALUATION.md step 10).
func firstChangeOnWay(entry string, check func(dir string) string) string {
	cur, rest := "/", strings.Split(entry, "/")
	lastLink, linkCount, targetPartsLeft := "", 0, 0
	if change := check(cur); change != "" {
		return change
	}
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		inTarget := targetPartsLeft > 0
		if inTarget {
			targetPartsLeft--
		}
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}

		next := filepath.Join(cur, name)
		fi, err := os.Lstat(next)
		switch {
		case isMissing(err) && inTarget:
			return fmt.Sprintf("%q is a dangling symlink", lastLink)
		case isMissing(err):
			return ""
		case err != nil && !isNotWritable(err):
			return fmt.Sprintf("%q cannot be checked: %v", next, err)
		case err == nil && fi.Mode()&os.ModeSymlink != 0:
			if linkCount++; linkCount > maxSymlinks {
				return fmt.Sprintf("%q leads through too many symlinks", entry)
			}
			target, err := os.Readlink(next)
			if err != nil {
				return fmt.Sprintf("%q cannot be checked: %v", next, err)
			}
			if filepath.IsAbs(target) {
				cur = "/"
			}
			parts := strings.Split(target, "/")
			lastLink, targetPartsLeft = next, targetPartsLeft+len(parts)
			rest = append(parts, rest...)
			continue
		}

		if change := check(next); change != "" {
			return change
		}
		cur = next
	}
	return ""
}

func dirChange(dir string, err error) string {
	switch {
	case err == nil:
		return fmt.Sprintf("%q is writable", dir)
	case isNotWritable(err), isMissing(err):
		return ""
	default:
		return fmt.Sprintf("%q cannot be checked: %v", dir, err)
	}
}

func isNotWritable(err error) bool {
	return errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EROFS)
}

func isMissing(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR)
}

func createProbeFile(dir string) error {
	f, err := os.CreateTemp(dir, ".shizo-probe-*")
	if err != nil {
		return err
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}
