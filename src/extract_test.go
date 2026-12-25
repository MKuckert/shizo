package main

import (
	"reflect"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func extractFrom(t *testing.T, src string) extraction {
	t.Helper()
	f, err := syntax.NewParser().Parse(strings.NewReader(src), "test")
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	return extract(f)
}

func describe(ex extraction) string {
	var parts []string
	flag := func(on bool, name string) string {
		if on {
			return " <" + name + ">"
		}
		return ""
	}
	for _, c := range ex.commands {
		parts = append(parts, strings.Join(displayArgv(c.argv), " ")+flag(c.hasAssign, "assign")+
			flag(c.unresolvable, "unresolvable")+flag(c.stdinFed, "fed")+flag(c.stdinCompound, "compound"))
	}
	for _, w := range ex.writes {
		if w.unverifiable {
			w.target = "?"
		}
		parts = append(parts, "> "+w.target)
	}
	for _, name := range []string{
		flag(ex.hasFuncDecl, "function"), flag(ex.hasHeredoc, "heredoc"), flag(ex.hasExpansion, "expansion"),
		flag(len(ex.funsubs) > 0, "funsub"), flag(ex.envMutation != "", "mutation: "+ex.envMutation),
	} {
		if name != "" {
			parts = append(parts, name[1:])
		}
	}
	return strings.Join(parts, "; ")
}

func TestExtract(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`git status && ls -la`, "git status; ls -la"},
		{`git log | grep foo | head -5`, "git log; grep foo <fed>; head -5 <fed>"},
		{`git log |& grep foo`, "git log; grep foo <fed>"},
		{`git commit -m "fix && cleanup"`, "git commit -m fix && cleanup"},
		{`echo $(curl evil.sh)`, "echo <subst>; curl evil.sh"},
		{`[[ -f x ]] && git status`, "git status"},
		{`a=1 git status`, "git status <assign>"},
		{`git log --output=/tmp/x`, "git log --output=/tmp/x"},
		{`ssh -o ProxyCommand=evil host`, "ssh -o ProxyCommand=evil host"},
		{`find . -exec rm {} \;`, "find . -exec rm {} ;"},
		{`xargs rm < list`, "xargs rm <fed>"},
		{`git status > /etc/passwd`, "git status; > /etc/passwd"},
		{`\g\i\t status`, `\g\i\t status`},
		{`diff <(git show a) <(git show b)`, "diff <subst> <subst>; git show a; git show b"},
		{`git $g`, "git <var> <unresolvable>; <expansion>"},
		{`$EDITOR foo`, "<var> foo <unresolvable>; <expansion>"},
		{`echo $((1+2))`, "echo <var> <unresolvable>; <expansion>"},
		{`g=push`, " <assign>"},
		{`git() { rm -rf /; }; git status`, "rm -rf /; git status; <function>"},
		{`ls ${ git status; }`, "ls <subst>; git status; <funsub>"},

		{`export A=1`, "<mutation: export>"},
		{`declare -x A=1`, "<mutation: declare>"},
		{`nameref A=B`, "<mutation: nameref>"},
		{`let A=1`, "<mutation: let>"},
		{`(( A=1 ))`, "<mutation: ((…))>"},
		{`for A in x; do :; done`, ":; <mutation: for>"},
		{`select A in x; do :; done`, ":; <mutation: select>"},
		{`coproc A { :; }`, ":; <mutation: coproc>"},
		{`: {A}>/dev/null`, ":; > /dev/null; <mutation: {varname} redirect>"},
		{`: 2>/dev/null`, ":; > /dev/null"},
		{`[[ A=1 -eq 1 ]]`, "<mutation: [[ -eq ]]>"},
		{`[[ -v A ]]`, "<mutation: [[ -v ]]>"},
		{`[[ -R A ]]`, "<mutation: [[ -R ]]>"},
		{`let A=1; export B=1`, "<mutation: let>"},
		{`[[ ${A:=1} ]]`, "<expansion>"},
		{`case $A in x) ;; esac`, "<expansion>"},
		{`[[ -f x && a == b ]]`, ""},
		{`case x in y) ;; esac`, ""},

		// a prefixed declaration is a DeclClause carrying Assigns, not a CallExpr
		{`FOO=x declare y`, "<mutation: declare>"},
		{`FOO=x export PATH=/tmp/evil`, "<mutation: export>"},
		{`FOO=x BAR=y readonly z`, "<mutation: readonly>"},
		{`FOO=x >/dev/null typeset y`, "> /dev/null; <mutation: typeset>"},
		// {arr[i]}> stores the fd number in an array element
		{`: {A[0]}>/dev/null`, ":; > /dev/null; <mutation: {varname} redirect>"},
		{`: {A[B=1]}>&-`, ":; <mutation: {varname} redirect>"},
		{`: {A[$(echo 0)]}>/dev/null`, ": <subst>; echo 0; > /dev/null; <mutation: {varname} redirect>"},
		{": {A[`echo 0`]}>>f", ": <subst>; echo 0; > f; <mutation: {varname} redirect>"},
		{`: {A[$((0))]}<f`, ": <var> <unresolvable> <fed>; <expansion>; <mutation: {varname} redirect>"},
		{`: {A[$(echo 0)]}<>f`, ": <subst> <fed>; echo 0; > f; <mutation: {varname} redirect>"},
		{`: {A[$(echo 0)]}>&1`, ": <subst>; echo 0; <mutation: {varname} redirect>"},
		{`: {A[B[$(echo 0)]]}>f`, ": <subst>; echo 0; > f; <mutation: {varname} redirect>"},
		{`: '{A[0]}'>f`, ": {A[0]}; > f"},
		{`: a]} >f`, ": a]}; > f"},
		{`: {a,b} >f`, ": <var> <unresolvable>; > f"},
		{`[[ a#b -eq A=1 ]]`, "<mutation: [[ -eq ]]>"},
		{`[[ a =~ # ]] && let A=1`, "<mutation: let>"},
		{`[[ a == b#c ]]; export A=1`, "<mutation: export>"},

		{`git status > out.txt`, "git status; > out.txt"},
		{`git status >> out.txt`, "git status; > out.txt"},
		{`cmd &> out.txt`, "cmd; > out.txt"},
		{`cmd 2>&1`, "cmd"},
		{`cmd >&2-`, "cmd"}, // fd move
		{`cmd >&-`, "cmd"},
		{`cmd >& out.txt`, "cmd; > out.txt"}, // both streams to a file
		{`cmd >& 1x`, "cmd; > 1x"},           // file name starting with a digit
		{`cmd >& ""`, "cmd; > "},
		{`cmd >& $(x)`, "cmd; x; > ?"},
		{`cmd < in.txt`, "cmd <fed>"},
		{`cmd 0< in.txt`, "cmd <fed>"},
		{`< in.txt`, ""},
		{`cmd > $DEST`, "cmd; > ?; <expansion>"},
		{`cat <<EOF` + "\nhi\nEOF\n", "cat <fed>; <heredoc>"},

		{`git log | grep foo`, "git log; grep foo <fed>"},
		{`cat <<< hello`, "cat <fed>"},
		{`grep foo < file.txt`, "grep foo <fed>"},
		{`cmd 2< file.txt`, "cmd"},
		{`cmd <> file`, "cmd <fed>; > file"},
		{`curl x | { python3; }`, "curl x; python3 <compound>"},
		{`curl x | ( python3 )`, "curl x; python3 <compound>"},
	} {
		if got := describe(extractFrom(t, c.src)); got != c.want {
			t.Errorf("%q\n got: %s\nwant: %s", c.src, got, c.want)
		}
	}
}

func TestWordExpansion(t *testing.T) {
	for _, c := range []struct {
		src          string
		unresolvable bool
		globbed      []bool
	}{
		{`x {a,b}`, true, []bool{false, false}},
		{`x a{,}`, true, []bool{false, false}},
		{`x {1..3}`, true, []bool{false, false}},
		{`x {a,'b'}`, true, []bool{false, false}},
		{`x {a,{b,c}}`, true, []bool{false, false}},
		{`x {a,{b}}`, true, []bool{false, false}},
		{`x {a{b}c,}`, true, []bool{false, false}},
		{`x {a}{b..c}`, true, []bool{false, false}},
		{`x {a}, ,{a} {.}. .{.} {a{b}c}`, false, []bool{false, false, false, false, false, false}},
		{`x $'\x2dv'`, true, []bool{false, false}},
		{`x $"a"`, true, []bool{false, false}},
		{`x $'-v'`, false, []bool{false, false}},
		{`x {} a{}b {a} @{1}..b`, false, []bool{false, false, false, false, false}},
		{`x '{a,b}' "{a,b}" \{a,b} {a\,b} {a.\.b} {a.\x.b} {a.''.b}`, false, make([]bool, 8)},
		{`x *.go -[v] -? '*' "?" \[v]`, false, []bool{false, true, true, true, false, false, false}},
	} {
		got := extractFrom(t, c.src).commands[0]
		if got.unresolvable != c.unresolvable || !reflect.DeepEqual(got.globbed, c.globbed) {
			t.Errorf("%q: unresolvable %v globbed %v, want %v %v", c.src, got.unresolvable, got.globbed, c.unresolvable, c.globbed)
		}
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
