package main

import (
	"slices"
	"strings"
	"testing"

	"shizo/src/gate"
)

func TestRuleOptions(t *testing.T) {
	for _, c := range []struct {
		name, action, cmd string
		argv              []string
		want              []string
	}{
		{"allow never offers HAS", "allow", "git", []string{"git", "push", "-f"}, []string{
			"ANY: allow git push -f ANY", "ANY: allow git push ANY", "ANY: allow git ANY",
			"exact: allow git push -f"}},
		{"bare command", "deny", "ls", []string{"ls"}, []string{
			"ANY: deny ls ANY", "exact: deny ls"}},
		{"path becomes the resolved one", "allow", "/p/tool.sh", []string{"./tool.sh", "a"}, []string{
			"ANY: allow /p/tool.sh a ANY", "ANY: allow /p/tool.sh ANY", "exact: allow /p/tool.sh a"}},
		{"HAS starts before the flag", "ask", "pnpm", []string{"pnpm", "test", "--reporter=line", "x"}, []string{
			"ANY: ask pnpm test --reporter=line x ANY", "ANY: ask pnpm test --reporter=line ANY", "ANY: ask pnpm test ANY", "ANY: ask pnpm ANY",
			"HAS --reporter: ask pnpm test HAS --reporter", "HAS --reporter: ask pnpm HAS --reporter",
			"HAS --reporter=line: ask pnpm test HAS --reporter=line", "HAS --reporter=line: ask pnpm HAS --reporter=line",
			"exact: ask pnpm test --reporter=line x"}},
		{"bundle offers its letters, each flag once", "deny", "rm", []string{"rm", "-rf", "-f"}, []string{
			"ANY: deny rm -rf -f ANY", "ANY: deny rm -rf ANY", "ANY: deny rm ANY",
			"HAS -rf: deny rm HAS -rf", "HAS -r: deny rm HAS -r", "HAS -f: deny rm HAS -f",
			"exact: deny rm -rf -f"}},
		{"placeholder only under ANY and HAS", "deny", "git", []string{"git", "log", "\x00subst", "-n"}, []string{
			"ANY: deny git log ANY", "ANY: deny git ANY",
			"HAS -n: deny git log HAS -n", "HAS -n: deny git HAS -n"}},
		{"line break only in the value", "ask", "git", []string{"git", "--msg=a\nb"}, []string{
			"ANY: ask git ANY", "HAS --msg: ask git HAS --msg"}},
		{"keywords are quoted", "allow", "x", []string{"x", "ANY", "reason"}, []string{
			"ANY: allow x 'ANY' 'reason' ANY", "ANY: allow x 'ANY' ANY", "ANY: allow x ANY", "exact: allow x 'ANY' 'reason'"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, o := range ruleOptions(c.action, c.cmd, c.argv) {
				got = append(got, strings.TrimSpace(o.mode+" "+o.flag)+": "+o.line())
				l, err := parseRuleLine(o.line())
				if err != nil || l.rule.Key() != o.rule.Key() || l.rule.Action != c.action {
					t.Errorf("%s does not read back as itself: %v", o.line(), err)
				}
				resolved := c.cmd
				if !strings.Contains(resolved, "/") {
					resolved = "/usr/bin/" + resolved
				}
				if !gate.MatchRule(c.argv, resolved, false, l.rule) {
					t.Errorf("%s does not match the command it was built from", o.line())
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestFlagSpellings(t *testing.T) {
	for w, want := range map[string]string{
		"--reporter=line": "--reporter --reporter=line",
		"--force":         "--force",
		"-f":              "-f",
		"-rf":             "-rf -r -f",
		"-o=x":            "-o -o=x",
		"-ab=x":           "-ab -ab=x -a -b",
		"-a-é":            "-a-é -a",
		"-":               "",
		"--":              "",
		"--=x":            "",
		"-=x":             "",
		"file":            "",
		"":                "",
		"\x00subst":       "",
	} {
		if got := strings.Join(flagSpellings(w), " "); got != want {
			t.Errorf("%q: %q, want %q", w, got, want)
		}
	}
}
