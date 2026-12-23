package main

import (
	"bytes"
	"os"
	"path/filepath"
	shizo "shizo"
	"strings"
	"testing"
)

// Both skill targets × both scopes write the rendered skill as a regular 0644
// file; re-running is a no-op. No wrapper is materialized for a skill.
func TestInstallSkill(t *testing.T) {
	engine := fakeEngine(t)
	want := renderSkill(shizo.Skill)
	proj, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		name, target string
		args         []string
	}{
		{"claude default", filepath.Join(proj, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill"}},
		{"claude project", filepath.Join(proj, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill", "--project"}},
		{"claude global", filepath.Join(home, ".claude", "skills", "shizo", "SKILL.md"), []string{"claude-skill", "--global"}},
		{"agents default", filepath.Join(proj, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill"}},
		{"agents project", filepath.Join(proj, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill", "--project"}},
		{"agents global", filepath.Join(home, ".agents", "skills", "shizo", "SKILL.md"), []string{"agents-skill", "--global"}},
	}
	for _, c := range cases {
		for _, d := range []string{proj, home} {
			os.RemoveAll(filepath.Join(d, ".claude"))
			os.RemoveAll(filepath.Join(d, ".agents"))
		}
		code, out, errb := runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "installed skill -> ") {
			t.Fatalf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
		}
		fi, err := os.Lstat(c.target)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o644 {
			t.Fatalf("%s: target = %v, %v; want a regular 0644 file", c.name, fi, err)
		}
		if got, err := os.ReadFile(c.target); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: content differs from the rendered skill: %v", c.name, err)
		}
		code, out, _ = runInstallIn(t, proj, c.args...)
		if code != 0 || !strings.Contains(out, "already installed -> ") {
			t.Errorf("%s rerun: code=%d out=%q", c.name, code, out)
		}
	}
	if _, err := os.Lstat(filepath.Join(engine, "shizo.sh")); !os.IsNotExist(err) {
		t.Errorf("skill install materialized a wrapper: %v", err)
	}
}

// An untouched render from an older shizo (valid marker, other content) is
// updated; a hand edit, a file without marker, a symlink, or a directory is
// refused and left as is. --local is a usage error.
func TestInstallSkillUpdateAndRefusals(t *testing.T) {
	fakeEngine(t)
	t.Setenv("HOME", t.TempDir())
	rel := filepath.Join(".agents", "skills", "shizo", "SKILL.md")

	for _, target := range []string{"claude-skill", "agents-skill"} {
		code, _, errb := runInstallIn(t, t.TempDir(), target, "--local")
		if code != 2 || !strings.Contains(errb, target+" has no --local scope") {
			t.Errorf("%s --local: code=%d err=%q", target, code, errb)
		}
	}

	stale := renderSkill([]byte("---\nname: shizo\n---\nold skill\n"))
	handEdited := bytes.Replace(renderSkill(shizo.Skill), []byte("shizo"), []byte("shizO"), 1)
	cases := []struct {
		name    string
		setup   func(target string)
		code    int
		out     string // stdout (code 0) or stderr (code 1) substring
		updated bool   // target holds the fresh render afterwards
	}{
		{"stale render", func(p string) { os.WriteFile(p, stale, 0o644) }, 0, "updated skill -> ", true},
		{"hand edited", func(p string) { os.WriteFile(p, handEdited, 0o644) }, 1, "already exists with different content — remove or move it first", false},
		{"no marker", func(p string) { os.WriteFile(p, shizo.Skill, 0o644) }, 1, "already exists with different content", false},
		{"symlink", func(p string) {
			real := filepath.Join(filepath.Dir(p), "real.md")
			os.WriteFile(real, renderSkill(shizo.Skill), 0o644)
			os.Symlink(real, p)
		}, 1, "is not a regular file — remove or move it first", false},
		{"directory", func(p string) { os.Mkdir(p, 0o755) }, 1, "is not a regular file", false},
	}
	for _, c := range cases {
		proj := t.TempDir()
		target := filepath.Join(proj, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		c.setup(target)
		before, _ := os.Lstat(target)
		beforeBytes, _ := os.ReadFile(target)

		code, out, errb := runInstallIn(t, proj, "agents-skill")
		msg := out
		if c.code != 0 {
			msg = errb
		}
		if code != c.code || !strings.Contains(msg, c.out) {
			t.Errorf("%s: code=%d out=%q err=%q", c.name, code, out, errb)
			continue
		}
		after, err := os.Lstat(target)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.updated {
			if got, _ := os.ReadFile(target); !bytes.Equal(got, renderSkill(shizo.Skill)) {
				t.Errorf("%s: not updated to the fresh render", c.name)
			}
			continue
		}
		afterBytes, _ := os.ReadFile(target)
		if after.Mode() != before.Mode() || !bytes.Equal(afterBytes, beforeBytes) {
			t.Errorf("%s: refused target was modified", c.name)
		}
	}
}

func TestSkillMarker(t *testing.T) {
	body := []byte("---\nname: x\n---\nhello\n")
	r := renderSkill(body)
	badMarker := append([]byte{}, r...)
	if i := len(badMarker) - len(" -->\n") - 1; badMarker[i] == '0' {
		badMarker[i] = '1'
	} else {
		badMarker[i] = '0'
	}
	if !bytes.HasPrefix(r, body) || !bytes.HasSuffix(r, []byte(" -->\n")) {
		t.Fatalf("render = %q", r)
	}
	if !bytes.Equal(renderSkill([]byte("a")), renderSkill([]byte("a\n"))) {
		t.Error("missing trailing newline not normalized")
	}
	for _, c := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"render", r, true},
		{"embedded render", renderSkill(shizo.Skill), true},
		{"empty-body render", renderSkill(nil), true},
		{"empty", nil, false},
		{"no marker", body, false},
		{"body edited", bytes.Replace(r, []byte("hello"), []byte("hellO"), 1), false},
		{"marker edited", badMarker, false},
		{"marker without newline", r[:len(r)-1], false},
		{"text after marker", append(append([]byte{}, r...), "x\n"...), false},
		{"marker twice", append(append([]byte{}, r...), r[len(body):]...), false},
	} {
		if got := isSkillRender(c.b); got != c.want {
			t.Errorf("%s: isSkillRender = %v, want %v", c.name, got, c.want)
		}
	}
}
