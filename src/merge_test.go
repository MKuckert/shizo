package main

import (
	"slices"
	"strings"
	"testing"
)

func TestMergeRules(t *testing.T) {
	for _, c := range []struct{ name, tier, draft, want string }{
		{"append", "allow ls ANY\n", "ask git push\ndeny rm ANY\n", "allow ls ANY\nask git push\ndeny rm ANY\n"},
		{"append to nothing", "", "allow ls", "allow ls\n"},
		{"append without final newline", "allow ls ANY", "ask git push", "allow ls ANY\nask git push\n"},
		{"append keeps CRLF", "allow ls ANY\r\n", "ask git push\r\n", "allow ls ANY\r\nask git push\r\n"},
		{"append CRLF without final newline", "# x\r\nallow ls ANY", "ask git push", "# x\r\nallow ls ANY\r\nask git push\r\n"},
		{"draft comments and blanks are not copied", "allow ls\n", "# why\n\n  \task git  push  ANY # note\n", "allow ls\nask git  push  ANY\n"},
		{"draft repeats a rule", "", "allow ls\nallow 'ls'\n", "allow ls\n"},
		{"draft gives the reason once", "", "deny ls reason \"a\"\ndeny ls\n", "deny ls reason \"a\"\n"},
		{"draft gives the reason second", "", "deny ls\ndeny ls reason \"a\"\n", "deny ls reason \"a\"\n"},
		{"STDIN is another rule", "deny git ANY\n", "deny STDIN git ANY\n", "deny git ANY\ndeny STDIN git ANY\n"},
		{"quoted keyword is another rule", "ask git ANY\n", "allow git 'ANY'\n", "ask git ANY\nallow git 'ANY'\n"},
		{"other tokens are another rule", "ask git ANY\n", "allow git status ANY\n", "ask git ANY\nallow git status ANY\n"},

		{"skip", "allow  git 'status' # x\n", "allow git status\n", "allow  git 'status' # x\n"},
		{"skip without final newline", "allow git status", "allow git status\n", "allow git status"},
		{"skip keeps duplicates", "allow ls\nallow ls\n", "allow ls\n", "allow ls\nallow ls\n"},
		{"same reason, other quoting", "deny ls reason \"a\"\n", "deny ls reason 'a'\n", "deny ls reason \"a\"\n"},
		{"no reason keeps the tier's", "deny ls reason \"a\"\n", "deny ls\n", "deny ls reason \"a\"\n"},
		{"quoted verb stays", "'deny' ls reason \"a\"\n", "deny ls reason 'b'\n", "'deny' ls reason 'b'\n"},
		{"other reason", "deny  ls  reason  \"a\"  # c\nallow x\n", "deny ls reason 'b c'\n", "deny  ls  reason  'b c'  # c\nallow x\n"},
		{"new reason", "deny ls ANY  # c\r\n", "deny ls ANY reason \"b\"\n", "deny ls ANY reason \"b\"  # c\r\n"},
		{"new reason without final newline", "deny ls", "deny ls reason \"b\"\n", "deny ls reason \"b\""},

		{"verb", "# head\n\n  deny\tgit   'status'  # why\nallow ls\n", "ask git status\n", "# head\n\n  ask\tgit   'status'  # why\nallow ls\n"},
		{"verb with CRLF", "deny ls\r\nallow x\r\n", "ask ls\n", "ask ls\r\nallow x\r\n"},
		{"verb without final newline", "deny ls", "ask ls\n", "ask ls"},
		{"quoted verb", "'deny' ls\n", "ask ls\n", "ask ls\n"},
		{"verb as an argument", "deny deny deny\n", "ask deny deny\n", "ask deny deny\n"},
		{"verb with STDIN", "deny STDIN sh ANY\ndeny sh ANY\n", "ask STDIN sh ANY\n", "ask STDIN sh ANY\ndeny sh ANY\n"},
		{"verb keeps the reason", "deny ls reason \"a\" # c\n", "ask ls\n", "ask ls reason \"a\" # c\n"},
		{"verb and reason", "deny ls reason \"a\" # c\n", "ask ls reason \"é\"\n", "ask ls reason \"é\" # c\n"},
		{"allow drops the reason", "deny git push  ANY   reason \"a\"  # c\n", "allow git push ANY\n", "allow git push  ANY  # c\n"},
		{"allow gets a reason", "allow ls # c\n", "deny ls reason \"a\"\n", "deny ls reason \"a\" # c\n"},
		{"multibyte before the edit", "\u00a0deny é 'ü ö' reason \"ä\" # ß\n", "ask é 'ü ö' reason \"x\"\n", "\u00a0ask é 'ü ö' reason \"x\" # ß\n"},

		{"only the draft's verb remains", "deny ls\n# k\nask ls\nallow x\n", "ask ls\n", "# k\nask ls\nallow x\n"},
		{"a third verb", "deny ls\nask ls\nallow x\n", "allow ls\n", "allow ls\nallow x\n"},
		{"deleted line keeps its comment", "  deny ls  # c\r\nask ls\r\n", "ask ls\n", "  # c\r\nask ls\r\n"},
		{"deleted last line", "ask ls\ndeny ls", "ask ls\n", "ask ls"},
		{"deleted line's reason survives", "deny ls\nask ls reason \"a\"\n", "deny ls\n", "deny ls reason \"a\"\n"},
		{"own reason wins over none", "allow ls\ndeny ls reason \"a\"\n", "deny ls\n", "deny ls reason \"a\"\n"},
		{"both reasons stay", "deny ls reason \"a\"\ndeny ls reason \"b\"\n", "ask ls\n", "ask ls reason \"a\"\nask ls reason \"b\"\n"},
		{"draft's reason replaces both", "deny ls reason \"a\"\ndeny ls reason \"b\"\n", "deny ls reason \"c\"\n", "deny ls reason \"c\"\n"},
		{"allow drops both reasons", "deny ls reason \"a\"\nask ls reason \"b\"\n", "allow ls\n", "allow ls\n"},

		{"project directive", "default deny\nallow ls\n", "deny ls\nask q\n", "default deny\ndeny ls\nask q\n"},
		{"unrelated lines", "sandbox nono\ntrust /bin\nbogus line\nallow 'x\n\tallow  y # z\n", "ask q\n", "sandbox nono\ntrust /bin\nbogus line\nallow 'x\n\tallow  y # z\nask q\n"},
	} {
		got, err := mergeRules(c.tier, c.draft)
		if err != nil || got != c.want {
			t.Errorf("%s:\n got %q (%v)\nwant %q", c.name, got, err, c.want)
			continue
		}
		if again, err := mergeRules(got, c.draft); err != nil || again != got {
			t.Errorf("%s: a second merge changes the tier: %q (%v)", c.name, again, err)
		}
	}
}

func TestMergeRulesRejectsDraft(t *testing.T) {
	for _, c := range []struct{ draft, want string }{
		{"trust /tmp", "not an allow, ask, or deny rule"},
		{"allow ls\nsandbox dangerously-none", "draft line 2"},
		{"stdin allow", "not an allow"},
		{"returntype automode", "not an allow"},
		{"default deny", "not an allow"},
		{"project-trust under-cwd", "not an allow"},
		{"alow ls", "not an allow"},
		{"allow ls\n\nallow 'x", "draft line 3: malformed"},
		{"allow", "at least one token"},
		{"allow ls; rm", "malformed"},
		{"allow ls reason \"a\"", "only deny and ask"},
		{"deny ls reason a", "one quoted text"},
		{"deny ls reason \"a\u202eb\"", "invisible"},
		{"allow ls '\u202e'", "must not contain control or invisible"},
		{"allow l\x00s", "must not contain control or invisible"},
		{"allow ls\rallow rm", "must not contain control or invisible"},
		{"allow ls\nask 'ls'", "two verbs"},
		{"deny ls reason \"a\"\ndeny ls reason \"b\"", "two reasons"},
		{"deny ls reason \"a\"\ndeny ls\ndeny ls reason \"b\"", "two reasons"},
		{`deny foo \  # c`, "quote its last argument"},
		{"", "no rules"},
		{"# only\n\n", "no rules"},
	} {
		got, err := mergeRules("allow x\n", c.draft)
		if err == nil || !strings.Contains(err.Error(), c.want) || got != "" {
			t.Errorf("%q: got %q, error %v, want %q", c.draft, got, err, c.want)
		}
	}
}

func TestMergeRulesCannotRewriteLine(t *testing.T) {
	for _, tier := range []string{`deny a\`, "deny \\\x00"} {
		draft := `deny 'a\' reason "b"` + "\n" + `deny '\' reason "b"`
		if got, err := mergeRules(tier, draft); err == nil || !strings.Contains(err.Error(), "in place") {
			t.Errorf("%q: got %q, error %v", tier, got, err)
		}
	}
}

func TestPairLines(t *testing.T) {
	for _, c := range []struct {
		name              string
		attested, current []string
		want              []string
	}{
		{"verb",
			[]string{`allow "ls"`, `deny "git" "status"`, `deny "rm"`},
			[]string{`allow "ls"`, `ask "a"`, `ask "git" "status"`, `deny "rm"`},
			[]string{`- deny "git" "status"`, `+ ask "git" "status"`, `+ ask "a"`}},
		{"verb and reason",
			[]string{`deny "git" ANY reason "a"`}, []string{`allow "git" ANY`, `deny "z"`},
			[]string{`- deny "git" ANY reason "a"`, `+ allow "git" ANY`, `+ deny "z"`}},
		{"reasons next to each other",
			[]string{`deny "a" reason "1"`, `deny "b" reason "1"`}, []string{`deny "a" reason "2"`, `deny "b" reason "2"`},
			[]string{`- deny "a" reason "1"`, `+ deny "a" reason "2"`, `- deny "b" reason "1"`, `+ deny "b" reason "2"`}},
		{"several old verbs",
			[]string{`allow "a"`, `deny "a"`}, []string{`ask "a"`},
			[]string{`- allow "a"`, `- deny "a"`, `+ ask "a"`}},
		{"a quoted reason and STDIN are part of the rule",
			[]string{`deny "a" "reason" "x"`, `deny STDIN "b"`, `deny "c" " reason "`}, []string{`ask "a"`, `ask "b"`, `ask "c"`},
			[]string{`- deny "a" "reason" "x"`, `- deny STDIN "b"`, `- deny "c" " reason "`, `+ ask "a"`, `+ ask "b"`, `+ ask "c"`}},
		{"directives and repeated lines stay",
			[]string{"trust /a", `allow "a"`}, []string{"trust /b", `allow "a"`, `allow "a"`},
			[]string{"- trust /a", "+ trust /b", `+ allow "a"`}},
	} {
		if got := pairLines(diffLines(c.attested, c.current)); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
