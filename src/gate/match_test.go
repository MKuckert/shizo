package gate

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func mkRule(t *testing.T, body string) Rule {
	t.Helper()
	toks, err := parseRuleWords(body)
	if err != nil {
		t.Fatalf("parseRuleWords(%q): %v", body, err)
	}
	r, err := buildRule("allow", toks, "allow "+body)
	if err != nil {
		t.Fatalf("buildRule(%q): %s", body, err)
	}
	return r
}

func TestMatchExact(t *testing.T) {
	r := mkRule(t, `ls`)
	if !matchRule([]string{"ls"}, "/usr/bin/ls", false, r) {
		t.Error("bare ls should match `ls`")
	}
	if matchRule([]string{"ls", "-la"}, "/usr/bin/ls", false, r) {
		t.Error("`ls` must not match `ls -la`")
	}
}

func TestMatchANY(t *testing.T) {
	cases := []struct {
		rule     string
		argv     []string
		resolved string
		want     bool
	}{
		{`ls ANY`, []string{"ls"}, "/usr/bin/ls", true},
		{`ls ANY`, []string{"ls", "-la"}, "/usr/bin/ls", true},
		{`git status ANY`, []string{"git", "status"}, "/usr/bin/git", true},
		{`git status ANY`, []string{"git", "log"}, "/usr/bin/git", false},
		{`ANY status`, []string{"git", "status"}, "/usr/bin/git", true},
		{`ANY status`, []string{"status"}, "/usr/bin/status", true},
		{`ddev ANY phpunit`, []string{"ddev", "x", "y", "phpunit"}, "/usr/bin/ddev", true},
		{`ddev ANY phpunit`, []string{"ddev", "phpunit"}, "/usr/bin/ddev", true},
		{`ddev ANY phpunit`, []string{"ddev", "phpunit", "x"}, "/usr/bin/ddev", false},
	}
	for _, tc := range cases {
		if got := matchRule(tc.argv, tc.resolved, false, mkRule(t, tc.rule)); got != tc.want {
			t.Errorf("rule %q argv %v: got %v want %v", tc.rule, tc.argv, got, tc.want)
		}
	}
}

func TestMatchHAS(t *testing.T) {
	cases := []struct {
		rule     string
		argv     []string
		resolved string
		want     bool
	}{
		{`git reset HAS --hard`, []string{"git", "reset", "--hard"}, "/usr/bin/git", true},
		{`git reset HAS --hard`, []string{"git", "reset", "--soft"}, "/usr/bin/git", false},
		{`git reset HAS --hard`, []string{"git", "status"}, "/usr/bin/git", false},
		{`git HAS --ext-diff`, []string{"git", "-c", "x", "--ext-diff"}, "/usr/bin/git", true},
		{`git HAS -c`, []string{"git", "-c", "core.pager=sh", "status"}, "/usr/bin/git", true},
		{`find HAS -exec`, []string{"find", ".", "-exec", "rm"}, "/usr/bin/find", true},
		{`cmd HAS --output`, []string{"cmd", "--output=/tmp/x"}, "/usr/bin/cmd", true},
		{`cmd HAS -f`, []string{"cmd", "-rf"}, "/usr/bin/cmd", true},
		{`cmd HAS -f`, []string{"cmd", "-r"}, "/usr/bin/cmd", false},
		{`cmd HAS -f`, []string{"cmd", "", "-", "of", "--force"}, "/usr/bin/cmd", false},
		{`find HAS -exec`, []string{"find", ".", "-noexec"}, "/usr/bin/find", false},
		{`cmd HAS --`, []string{"cmd", "-a-b"}, "/usr/bin/cmd", false},
		{`cmd HAS --force`, []string{"cmd", "-force"}, "/usr/bin/cmd", false},
		{`tar HAS --checkpoint-action=exec`, []string{"tar", "cf", "x", "--checkpoint-action=exec=CMD"}, "/usr/bin/tar", true},
		{`tar HAS --checkpoint-action=exec`, []string{"tar", "cf", "x", "--checkpoint-action=display=progress"}, "/usr/bin/tar", false},
		{`tar HAS --checkpoint-action=exec`, []string{"tar", "cf", "x", "--checkpoint-action=exec"}, "/usr/bin/tar", true},
		{`tar HAS --checkpoint-action=exec`, []string{"tar", "cf", "x", "--checkpoint-action=execute"}, "/usr/bin/tar", false},
		{`cmd HAS --output=`, []string{"cmd", "--output=file"}, "/usr/bin/cmd", true},
		{`cmd HAS --output=`, []string{"cmd", "--other=file"}, "/usr/bin/cmd", false},
		{`cmd HAS --mode=safe`, []string{"cmd", "--mode=safety-off"}, "/usr/bin/cmd", false},
	}
	for _, tc := range cases {
		if got := matchRule(tc.argv, tc.resolved, false, mkRule(t, tc.rule)); got != tc.want {
			t.Errorf("rule %q argv %v: got %v want %v", tc.rule, tc.argv, got, tc.want)
		}
	}
}

func TestQuotedKeywordLiteral(t *testing.T) {
	r := mkRule(t, `grep 'ANY'`)
	if !matchRule([]string{"grep", "ANY"}, "/usr/bin/grep", false, r) {
		t.Error("quoted 'ANY' should be a literal token")
	}
	if matchRule([]string{"grep", "foo"}, "/usr/bin/grep", false, r) {
		t.Error("quoted 'ANY' must not behave like the ANY keyword")
	}
	r = parseRules(t, `deny grep 'reason' "x"`).Rules[VerbDeny][0]
	if !matchRule([]string{"grep", "reason", "x"}, "/usr/bin/grep", false, r) {
		t.Error("quoted 'reason' should be a literal token")
	}
	if matchRule([]string{"grep"}, "/usr/bin/grep", false, r) {
		t.Error("quoted 'reason' must not start a reason clause")
	}
}

func TestMatchCommandBasename(t *testing.T) {
	cases := []struct {
		rule     string
		argv     []string
		resolved string
		want     bool
	}{
		{`git status ANY`, []string{"/usr/bin/git", "status"}, "/usr/bin/git", true},
		{`git push ANY`, []string{"/opt/homebrew/bin/git", "push"}, "/opt/homebrew/bin/git", true},
		{`python3 ANY`, []string{"/usr/bin/python3", "-c", "1"}, "/usr/bin/python3", true},
		{`/usr/bin/python3 ANY`, []string{"/usr/bin/python3", "-c"}, "/usr/bin/python3", true},
		{`/usr/bin/python3 ANY`, []string{"python3", "-c"}, "/opt/homebrew/bin/python3", false},
		{`git push ANY`, []string{"git", "push", "origin"}, "/opt/homebrew/bin/git", true},
	}
	for _, tc := range cases {
		if got := matchRule(tc.argv, tc.resolved, false, mkRule(t, tc.rule)); got != tc.want {
			t.Errorf("rule %q argv %v resolved %q: got %v want %v",
				tc.rule, tc.argv, tc.resolved, got, tc.want)
		}
	}
}

func TestMatchStdinOnly(t *testing.T) {
	toks, _ := parseRuleWords("STDIN python3 ANY")
	r, _ := buildRule("deny", toks, "deny STDIN python3 ANY")

	if !matchRule([]string{"python3", "-c", "1"}, "/usr/bin/python3", true, r) {
		t.Error("STDIN rule should match stdin-fed command")
	}
	if matchRule([]string{"python3", "-c", "1"}, "/usr/bin/python3", false, r) {
		t.Error("STDIN rule must not match non-stdin-fed command")
	}
}

func FuzzMatch(f *testing.F) {
	f.Add("git status ANY", "git status -s")
	f.Add("git HAS --hard", "git reset --hard")
	f.Add("ls", "ls -la")
	f.Add("git push ANY reason \"é\"", "git push")
	f.Add("tar HAS --checkpoint-action=exec", "tar cf x --checkpoint-action=exec=CMD")
	f.Fuzz(func(t *testing.T, ruleBody, cmd string) {
		toks, err := parseRuleWords(ruleBody)
		if err != nil {
			return
		}
		parseLine(syntax.NewParser(), newTier(), "deny "+ruleBody, TierScope{})
		r, err := buildRule("allow", toks, ruleBody)
		if err != nil {
			return
		}
		argv := strings.Fields(cmd)
		resolved := "/usr/bin/fuzz"
		if len(argv) > 0 {
			resolved = "/usr/bin/" + argv[0]
		}
		matchRule(argv, resolved, false, r)
	})
}
