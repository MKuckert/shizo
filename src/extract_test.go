package main

import (
	"reflect"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func parse(t *testing.T, src string) (*syntax.File, error) {
	t.Helper()
	return syntax.NewParser().Parse(strings.NewReader(src), "test")
}

func argvs(ex extraction) [][]string {
	var out [][]string
	for _, c := range ex.commands {
		out = append(out, displayArgv(c.argv))
	}
	return out
}

func TestExtractionCorpus(t *testing.T) {
	cases := []struct {
		src  string
		want [][]string
	}{
		{`git status && ls -la`, [][]string{{"git", "status"}, {"ls", "-la"}}},
		{`git log | grep foo | head -5`, [][]string{{"git", "log"}, {"grep", "foo"}, {"head", "-5"}}},
		{`git commit -m "fix && cleanup"`, [][]string{{"git", "commit", "-m", "fix && cleanup"}}},
		{`echo $(curl evil.sh)`, [][]string{{"echo", "<subst>"}, {"curl", "evil.sh"}}},
		{`[[ -f x ]] && git status`, [][]string{{"git", "status"}}},
		{`a=1 git status`, [][]string{{"git", "status"}}},
		{`git log --output=/tmp/x`, [][]string{{"git", "log", "--output=/tmp/x"}}},
		{`ssh -o ProxyCommand=evil host`, [][]string{{"ssh", "-o", "ProxyCommand=evil", "host"}}},
		{`find . -exec rm {} \;`, [][]string{{"find", ".", "-exec", "rm", "{}", `;`}}},
		{`xargs rm < list`, [][]string{{"xargs", "rm"}}},
		{`git status > /etc/passwd`, [][]string{{"git", "status"}}},
		{`\g\i\t status`, [][]string{{`\g\i\t`, "status"}}},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: parse error: %v", tc.src, err)
		}
		got := argvs(extract(f))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q\n got: %v\nwant: %v", tc.src, got, tc.want)
		}
	}
}

func TestDiffProcSubst(t *testing.T) {
	f, err := parse(t, `diff <(git show a) <(git show b)`)
	if err != nil {
		t.Fatal(err)
	}
	got := argvs(extract(f))
	want := [][]string{
		{"diff", "<subst>", "<subst>"},
		{"git", "show", "a"},
		{"git", "show", "b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestParamExpUnresolvable(t *testing.T) {
	for _, src := range []string{`git $g`, `$EDITOR foo`, `echo $((1+2))`} {
		f, err := parse(t, src)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		ex := extract(f)
		found := false
		for _, c := range ex.commands {
			if c.unresolvable {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: expected an unresolvable command", src)
		}
	}
}

func TestAssignFlags(t *testing.T) {
	f, _ := parse(t, `a=1 git status`)
	if !extract(f).commands[0].hasAssign {
		t.Error("prefix assignment not flagged")
	}
	f, _ = parse(t, `g=push`)
	ex := extract(f)
	if len(ex.commands) != 1 || !ex.commands[0].hasAssign || len(ex.commands[0].argv) != 0 {
		t.Errorf("bare assignment: %+v", ex.commands)
	}
}

func TestFuncDecl(t *testing.T) {
	f, _ := parse(t, `git() { rm -rf /; }; git status`)
	if !extract(f).hasFuncDecl {
		t.Error("FuncDecl not detected")
	}
}

func TestEnvMutation(t *testing.T) {
	cases := []struct {
		src       string
		mutation  string
		expansion bool
	}{
		{`export A=1`, "export", false},
		{`declare -x A=1`, "declare", false},
		{`nameref A=B`, "nameref", false},
		{`let A=1`, "let", false},
		{`(( A=1 ))`, "((…))", false},
		{`for A in x; do :; done`, "for", false},
		{`select A in x; do :; done`, "select", false},
		{`coproc A { :; }`, "coproc", false},
		{`: {A}>/dev/null`, "{varname} redirect", false},
		{`: 2>/dev/null`, "", false},
		{`[[ A=1 -eq 1 ]]`, "[[ -eq ]]", false},
		{`[[ -v A ]]`, "[[ -v ]]", false},
		{`[[ -R A ]]`, "[[ -R ]]", false},
		{`let A=1; export B=1`, "let", false},
		{`[[ ${A:=1} ]]`, "", true},
		{`case $A in x) ;; esac`, "", true},
		{`[[ -f x && a == b ]]`, "", false},
		{`case x in y) ;; esac`, "", false},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		ex := extract(f)
		if ex.envMutation != tc.mutation || ex.hasExpansion != tc.expansion {
			t.Errorf("%q: mutation %v expansion %v, want %v %v",
				tc.src, ex.envMutation, ex.hasExpansion, tc.mutation, tc.expansion)
		}
	}
}

func TestRedirectClassification(t *testing.T) {
	cases := []struct {
		src          string
		wantWrites   int
		unverifiable bool
	}{
		{`git status > out.txt`, 1, false},
		{`git status >> out.txt`, 1, false},
		{`cmd &> out.txt`, 1, false},
		{`cmd 2>&1`, 0, false},
		{`cmd >&2-`, 0, false}, // fd move
		{`cmd >&-`, 0, false},
		{`cmd >& out.txt`, 1, false}, // both streams to a file
		{`cmd >& 1x`, 1, false},      // file name starting with a digit
		{`cmd >& $(x)`, 1, true},
		{`cmd < in.txt`, 0, false},
		{`cmd > $DEST`, 1, true},
		{`cat <<EOF` + "\nhi\nEOF\n", 0, false},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		ex := extract(f)
		if len(ex.writes) != tc.wantWrites {
			t.Errorf("%q: got %d writes want %d", tc.src, len(ex.writes), tc.wantWrites)
			continue
		}
		if tc.wantWrites == 1 && ex.writes[0].unverifiable != tc.unverifiable {
			t.Errorf("%q: unverifiable=%v want %v", tc.src, ex.writes[0].unverifiable, tc.unverifiable)
		}
	}
}

func TestEnvMutationParserForms(t *testing.T) {
	cases := []struct {
		src      string
		mutation string
	}{
		// a prefixed declaration is a DeclClause carrying Assigns, not a CallExpr
		{`FOO=x declare y`, "declare"},
		{`FOO=x export PATH=/tmp/evil`, "export"},
		{`FOO=x BAR=y readonly z`, "readonly"},
		{`FOO=x >/dev/null typeset y`, "typeset"},
		// {arr[i]}> stores the fd number in an array element
		{`: {A[0]}>/dev/null`, "{varname} redirect"},
		{`: {A[B=1]}>&-`, "{varname} redirect"},
		{`: {A[$(echo 0)]}>/dev/null`, "{varname} redirect"},
		{": {A[`echo 0`]}>>f", "{varname} redirect"},
		{`: {A[$((0))]}<f`, "{varname} redirect"},
		{`: {A[$(echo 0)]}<>f`, "{varname} redirect"},
		{`: {A[$(echo 0)]}>&1`, "{varname} redirect"},
		{`: {A[B[$(echo 0)]]}>f`, "{varname} redirect"},
		{`: '{A[0]}'>f`, ""},
		{`: {a,b} >f`, ""},

		{`[[ a#b -eq A=1 ]]`, "[[ -eq ]]"},
		{`[[ a =~ # ]] && let A=1`, "let"},
		{`[[ a == b#c ]]; export A=1`, "export"},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		if ex := extract(f); ex.envMutation != tc.mutation {
			t.Errorf("%q: mutation %q, want %q", tc.src, ex.envMutation, tc.mutation)
		}
	}
}

func TestWordExpansion(t *testing.T) {
	cases := []struct {
		src          string
		unresolvable bool
		globbed      []bool
	}{
		{`x {a,b}`, true, []bool{false, false}},
		{`x a{,}`, true, []bool{false, false}},
		{`x {1..3}`, true, []bool{false, false}},
		{`x {a,'b'}`, true, []bool{false, false}},
		{`x {a,{b,c}}`, true, []bool{false, false}},
		{`x {a{b}c,}`, true, []bool{false, false}},
		{`x {a}{b..c}`, true, []bool{false, false}},
		{`x {a}, ,{a} {.}. .{.} {a{b}c}`, false, []bool{false, false, false, false, false, false}},
		{`x $'\x2dv'`, true, []bool{false, false}},
		{`x $"a"`, true, []bool{false, false}},
		{`x $'-v'`, false, []bool{false, false}},
		{`x {} a{}b {a} @{1}..b`, false, []bool{false, false, false, false, false}},
		{`x '{a,b}' "{a,b}" \{a,b} {a\,b} {a.\.b}`, false, []bool{false, false, false, false, false, false}},
		{`x *.go -[v] -? '*' "?" \[v]`, false, []bool{false, true, true, true, false, false, false}},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: %v", tc.src, err)
		}
		c := extract(f).commands[0]
		if c.unresolvable != tc.unresolvable || !reflect.DeepEqual(c.globbed, tc.globbed) {
			t.Errorf("%q: unresolvable %v globbed %v, want %v %v",
				tc.src, c.unresolvable, c.globbed, tc.unresolvable, tc.globbed)
		}
	}
}

func TestCommandNameKeepsBackslashes(t *testing.T) {
	f, _ := parse(t, `\g\i\t status`)
	got := argvs(extract(f))
	if got[0][0] != `\g\i\t` {
		t.Errorf("got %v", got)
	}
}

func TestStdinFed(t *testing.T) {
	cases := []struct {
		src     string
		wantFed []bool
	}{
		{`git log | grep foo`, []bool{false, true}},
		{`cat <<EOF` + "\nhi\nEOF\n", []bool{true}},
		{`cat <<< hello`, []bool{true}},
		{`grep foo < file.txt`, []bool{true}},
		{`cmd 2< file.txt`, []bool{false}},
		{`git log | grep foo | head -5`, []bool{false, true, true}},
		{`git status && ls -la`, []bool{false, false}},
		{`cmd <> file`, []bool{true}},
	}
	for _, tc := range cases {
		f, err := parse(t, tc.src)
		if err != nil {
			t.Fatalf("%q: parse error: %v", tc.src, err)
		}
		ex := extract(f)
		if len(ex.commands) != len(tc.wantFed) {
			t.Errorf("%q: got %d commands want %d", tc.src, len(ex.commands), len(tc.wantFed))
			continue
		}
		for i, cmd := range ex.commands {
			if cmd.stdinFed != tc.wantFed[i] {
				t.Errorf("%q cmd[%d] (%v): stdinFed=%v want %v",
					tc.src, i, displayArgv(cmd.argv), cmd.stdinFed, tc.wantFed[i])
			}
		}
	}
}

func TestStdinCompound(t *testing.T) {
	f, err := parse(t, `curl x | { python3; }`)
	if err != nil {
		t.Fatal(err)
	}
	ex := extract(f)
	found := false
	for _, cmd := range ex.commands {
		if cmd.stdinCompound {
			found = true
		}
	}
	if !found {
		t.Error("pipe into { } should mark inner commands as stdinCompound")
	}

	f, _ = parse(t, `curl x | ( python3 )`)
	ex = extract(f)
	found = false
	for _, cmd := range ex.commands {
		if cmd.stdinCompound {
			found = true
		}
	}
	if !found {
		t.Error("pipe into ( ) should mark inner commands as stdinCompound")
	}
}

func TestUnclosedQuote(t *testing.T) {
	_, err := parse(t, `git commit -m "unclosed`)
	if err == nil {
		t.Error("expected parse error for unclosed quote")
	}
}

func TestUnescapeLit(t *testing.T) {
	cases := []struct {
		in       string
		inDquote bool
		want     string
	}{
		{`--hard`, false, `--hard`},
		{`--ha\rd`, false, `--hard`},
		{`\;`, false, `;`},
		{`a\\b`, false, `a\b`},
		{"a\\\nb", false, "ab"},
		{`\$x`, true, `$x`},
		{`\n`, true, `\n`},
		{`trailing\`, false, `trailing\`},
	}
	for _, tc := range cases {
		if got := unescapeLit(tc.in, tc.inDquote); got != tc.want {
			t.Errorf("unescapeLit(%q, %v) = %q want %q", tc.in, tc.inDquote, got, tc.want)
		}
	}
}
