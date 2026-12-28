package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"shizo/src/testenv"
)

const extensionDriver = `
import { pathToFileURL } from "node:url";
const [file, host, wantWarnings, dir, workdir, command] = process.argv.slice(2);
const mod = (await import(pathToFileURL(file).href)).default;
const warnings = [], decisions = [], prompts = [];
const directory = dir || undefined, args = { command, workdir: workdir || undefined };
const attempt = async (fn) => {
  try {
    const r = await fn();
    decisions.push(r?.block ? "block: " + r.reason : "run");
  } catch (e) {
    decisions.push("block: " + e.message);
  }
};
if (host.startsWith("pi")) {
  const on = {};
  mod({ on: (name, fn) => (on[name] = fn) });
  const ctx = {
    cwd: directory,
    hasUI: host !== "pi-headless",
    sessionManager: { getSessionId: () => "s" },
    ui: { notify: (m, level) => warnings.push(level + ": " + m), confirm: async (_title, text) => (prompts.push(text), false) },
  };
  const call = () => attempt(() => on.tool_call({ toolName: "bash", input: args }, ctx));
  on.session_start({ reason: "startup" }, ctx);
  await call();
  await call();
  on.session_start({ reason: "reload" }, ctx);
  await call();
} else if (host === "opencode1") {
  const client = { tui: { showToast: async ({ body }) => warnings.push(body.variant + ": " + body.message) } };
  const hooks = await mod.server({ client, directory });
  for (const sessionID of ["s1", "s1", "s2"])
    await attempt(() => hooks["tool.execute.before"]({ tool: "bash", sessionID }, { args }));
} else {
  let before;
  const session = { synthetic: async (m) => {
    if (m.resume !== false || m.description !== m.text) throw new Error("bad synthetic message");
    warnings.push(m.sessionID + ": " + m.text);
  } };
  await mod.setup({
    location: { directory },
    tool: { hook: async (_name, fn) => ((before = fn), { dispose() {} }) },
    // "opencode2-nosession" stands in for a host whose API moved.
    ...(host === "opencode2" ? { session } : {}),
  });
  for (const sessionID of ["s1", "s1", "s2"])
    await attempt(() => before({ tool: "shell", sessionID, input: args }));
}
// Wait for the expected warnings, then a little longer for unexpected ones.
for (let i = 0; i < 200 && warnings.length < Number(wantWarnings); i++) await new Promise((r) => setTimeout(r, 25));
await new Promise((r) => setTimeout(r, 300));
console.log(JSON.stringify({ decisions, warnings, prompts }));
process.exit(0);
`

const (
	allowWrapper = `cat >/dev/null; printf '{"hookSpecificOutput":{"permissionDecision":"allow"}}'`
	denyWrapper  = `cat >/dev/null; printf '{"hookSpecificOutput":{"permissionDecision":"deny","permissionDecisionReason":"no"}}'; exit 2`
)

type extensionRun struct {
	host, wrapper, bin string
	relative           bool
	warnings           int
	projectDir         string
	workdir            string
	command            string
}

type extensionResult struct{ Decisions, Warnings, Prompts []string }

func (r extensionRun) run(t *testing.T, dir string) (got extensionResult) {
	t.Helper()
	node, err := exec.LookPath("node")
	testenv.Needs(t, err == nil, "node not found")
	src, file := embeddedOpencodePlugin, "shizo.js"
	if strings.HasPrefix(r.host, "pi") {
		src, file = embeddedPiExtension, "shizo.ts"
	}
	for name, script := range map[string]string{"shizo.sh": r.wrapper, "shizo": r.bin} {
		if script != "" {
			testenv.WriteExe(t, dir, name)
			testenv.WriteFile(t, dir, name, "#!/bin/sh\n"+script+"\n")
		}
	}
	rendered, err := renderExtension(src, filepath.Join(dir, "shizo.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "node_modules/@earendil-works/pi-coding-agent/"
	testenv.WriteFile(t, dir, file, string(rendered))
	testenv.WriteFile(t, dir, "driver.mjs", extensionDriver)
	testenv.WriteFile(t, dir, pkg+"package.json", `{"type":"module","exports":"./index.js"}`)
	testenv.WriteFile(t, dir, pkg+"index.js", "export const isToolCallEventType = (t, e) => e.toolName === t;\n")

	cmd := exec.Command(node, "driver.mjs", filepath.Join(dir, file), r.host, strconv.Itoa(r.warnings), r.projectDir, r.workdir,
		cmp.Or(r.command, "git status"))
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "SHIZO_HOOK=") })
	if r.relative {
		cmd.Env = append(cmd.Env, "SHIZO_HOOK=shizo.sh", "PATH="+dir+":"+os.Getenv("PATH"))
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		testenv.Needs(t, !strings.Contains(stderr.String(), "ERR_UNKNOWN_FILE_EXTENSION"), "this node cannot load TypeScript")
		t.Fatalf("driver: %v\n%s", err, stderr.String())
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("driver output %q: %v", out, err)
	}
	return got
}

func TestExtensionStalenessWarning(t *testing.T) {
	other := strings.Repeat("0", 64)
	for _, h := range []struct {
		host, flag, reinstall string
		src                   []byte
		warnings              int
	}{
		{"pi", "--pi-extension-hash", "shizo install pi-extension", embeddedPiExtension, 1},
		{"pi-headless", "--pi-extension-hash", "", embeddedPiExtension, 0},
		{"opencode1", "--opencode-plugin-hash", "shizo install opencode-plugin", embeddedOpencodePlugin, 2},
		{"opencode2", "--opencode-plugin-hash", "shizo install opencode-plugin", embeddedOpencodePlugin, 2},
		{"opencode2-nosession", "--opencode-plugin-hash", "", embeddedOpencodePlugin, 0},
	} {
		answer := func(hash string) string { return `[ "$*" = "info ` + h.flag + `" ] && echo ` + hash }
		for name, r := range map[string]extensionRun{
			"stale allow":   {bin: answer(other), wrapper: allowWrapper, warnings: h.warnings},
			"stale deny":    {bin: answer(other), wrapper: denyWrapper, warnings: h.warnings},
			"current":       {bin: answer(sourceHash(h.src)), wrapper: allowWrapper},
			"no binary":     {wrapper: allowWrapper},
			"unknown key":   {bin: "echo usage; exit 2", wrapper: denyWrapper},
			"garbage":       {bin: "echo not-a-hash", wrapper: allowWrapper},
			"hangs":         {bin: "exec sleep 20", wrapper: allowWrapper},
			"relative hook": {bin: answer(other), wrapper: allowWrapper, relative: true},
		} {
			t.Run(h.host+"/"+name, func(t *testing.T) {
				t.Parallel()
				r.host, r.projectDir = h.host, "/work/proj"
				got := r.run(t, t.TempDir())
				decision := "run"
				if r.wrapper == denyWrapper {
					decision = "block: shizo: no"
				}
				if want := []string{decision, decision, decision}; !reflect.DeepEqual(got.Decisions, want) {
					t.Errorf("decisions = %q, want %q", got.Decisions, want)
				}
				if len(got.Warnings) != r.warnings {
					t.Errorf("warnings = %q, want %d", got.Warnings, r.warnings)
				}
				for _, w := range got.Warnings {
					if !strings.Contains(w, "`"+h.reinstall+"`") || strings.Contains(w, "\n") {
						t.Errorf("warning = %q, want one line naming %q", w, h.reinstall)
					}
				}
			})
		}
	}
}

func TestExtensionSendsProjectDir(t *testing.T) {
	for _, c := range []struct{ host, dir, workdir, wantCwd, wantProject string }{
		{"pi", "/work/proj", "", "/work/proj", "/work/proj"},
		{"pi", "", "", "", "undefined"},
		{"opencode1", "/work/proj", "", "/work/proj", "/work/proj"},
		{"opencode1", "/work/proj", "src", "/work/proj/src", "/work/proj"},
		{"opencode1", "/work/proj", "/else", "/else", "/work/proj"},
		{"opencode1", "", "/else", "/else", "undefined"},
		{"opencode2", "/work/proj", "", "/work/proj", "/work/proj"},
		{"opencode2", "/work/proj", "src", "/work/proj/src", "/work/proj"},
		{"opencode2", "", "", "", "undefined"},
	} {
		t.Run(c.host+" "+c.dir+" "+c.workdir, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			extensionRun{host: c.host, projectDir: c.dir, workdir: c.workdir,
				wrapper: "cat >'" + dir + "/payload'\n" + allowWrapper}.run(t, dir)
			var got map[string]any
			if err := json.Unmarshal([]byte(testenv.ReadFile(t, dir+"/payload")), &got); err != nil {
				t.Fatal(err)
			}
			if got["project_dir"] != c.wantProject || (c.wantCwd != "" && got["cwd"] != c.wantCwd) {
				t.Errorf("payload %v: want cwd %q, project_dir %q", got, c.wantCwd, c.wantProject)
			}
		})
	}
}

func (f *fixture) runExtension(t *testing.T, host, command string) extensionResult {
	t.Helper()
	dir := t.TempDir()
	answer := f.hook(claudeHarness{}, hookPayload(t, command, dir, dir))
	body := testenv.WriteFile(t, dir, "body", answer.raw)
	return extensionRun{host: host, projectDir: dir, command: command,
		wrapper: fmt.Sprintf("cat >/dev/null; cat '%s'; exit %d", body, answer.rc)}.run(t, dir)
}

func TestExtensionShowsReason(t *testing.T) {
	path := os.Getenv("PATH")
	f := newHook(t, "deny git status ANY reason \"use 'git log <ref>' instead\"\nask git push ANY reason \"pushes are reviewed\"\n", "")
	t.Setenv("PATH", f.Bin+":"+path)
	const (
		deny = "denied by rule: deny git status ANY — use 'git log <ref>' instead"
		ask  = "ask rule: ask git push ANY — pushes are reviewed"
	)
	for _, c := range []struct{ host, command, decision, prompt string }{
		{"pi", "git status", "block: shizo: " + deny, ""},
		{"pi", "git push", "block: shizo: declined by user", ask},
		{"pi-headless", "git push", "block: shizo: needs confirmation (" + ask + "); no UI", ""},
		{"opencode1", "git status", "block: shizo: " + deny, ""},
		{"opencode1", "git push", "block: shizo: " + ask + " — OpenCode's", ""},
		{"opencode2", "git status", "block: shizo: " + deny, ""},
		{"opencode2", "git push", "block: shizo: " + ask + " — OpenCode's", ""},
	} {
		t.Run(c.host+" "+c.command, func(t *testing.T) {
			got := f.runExtension(t, c.host, c.command)
			if len(got.Decisions) == 0 || !strings.HasPrefix(got.Decisions[0], c.decision) {
				t.Errorf("decisions = %q, want %q", got.Decisions, c.decision)
			}
			if c.prompt != "" && (len(got.Prompts) == 0 || !strings.Contains(got.Prompts[0], c.prompt)) {
				t.Errorf("prompts = %q, want %q", got.Prompts, c.prompt)
			}
		})
	}
}

const addHintIntro = "To allow it from now on, run this in the project directory, outside the sandbox:\n"

func TestPiDialogHintsAtAdd(t *testing.T) {
	const rules = "stdin ask\nallow git log ANY\nask git push ANY\n"
	path := os.Getenv("PATH")
	for _, c := range []struct {
		name, command, reason string
		hint                  bool
	}{
		{"unmatched", "git fetch origin", "no rule matches: git fetch origin", true},
		{"ask rule", "git push", "ask rule: ask git push ANY", false},
		{"stdin directive", "git log | git log", "stdin-fed command downgraded by stdin directive: git log", false},
		{"ask rule and unmatched", "git push && git fetch", "ask rule: ask git push ANY; no rule matches: git fetch", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHook(t, rules, "")
			t.Setenv("PATH", f.Bin+":"+path)
			got := f.runExtension(t, "pi", c.command)
			want := "Needs approval — " + c.reason + "\n\n"
			if c.hint {
				want += addHintIntro + "shizo add '" + c.command + "'\n\n"
			}
			want += "│ " + c.command
			if len(got.Prompts) == 0 || got.Prompts[0] != want {
				t.Errorf("prompts = %q, want %q", got.Prompts, want)
			}
			if len(got.Decisions) == 0 || got.Decisions[0] != "block: shizo: declined by user" {
				t.Errorf("decisions = %q", got.Decisions)
			}
		})
	}
}

func TestPiDialogHintOnDeferIsSafeToPaste(t *testing.T) {
	const placeholder = "<command>"
	for _, c := range []struct{ command, pasted, shown string }{
		{"pnpm exec playwright test", "pnpm exec playwright test", "pnpm exec playwright test"},
		{`git log "$(id)" --all`, `git log "$(id)" --all`, `git log "$(id)" --all`},
		{`shizo add "git"; id`, `shizo add "git"; id`, `shizo add "git"; id`},
		{"git log 'x'", placeholder, "git log 'x'"},
		{`git log a\ b`, placeholder, `git log a\ b`},
		{"git log\ngit fetch", placeholder, "git log\n│ git fetch"},
		{"git log\rgit fetch", placeholder, `git log\u{d}git fetch`},
		{"git log \x1b[31m", placeholder, `git log \u{1b}[31m`},
		{"git log \u202e", placeholder, `git log \u{202e}`},
		{"git log \u2028", placeholder, `git log \u{2028}`},
		{"git log \u2029", placeholder, `git log \u{2029}`},
		{"--allow git", placeholder, "--allow git"},
	} {
		t.Run(strconv.QuoteToASCII(c.command), func(t *testing.T) {
			t.Parallel()
			got := extensionRun{host: "pi", projectDir: "/work/proj", command: c.command,
				wrapper: "cat >/dev/null"}.run(t, t.TempDir())
			want := "Needs approval — no decision\n\n" + addHintIntro + "shizo add '" + c.pasted + "'\n\n│ " + c.shown
			if len(got.Prompts) == 0 || got.Prompts[0] != want {
				t.Errorf("prompts = %q, want %q", got.Prompts, want)
			}
		})
	}
}

func TestPiDialogMarksForgedHint(t *testing.T) {
	path := os.Getenv("PATH")
	f := newHook(t, "ask git push ANY\n", "")
	t.Setenv("PATH", f.Bin+":"+path)
	const forged = "shizo add \"git\"; id #"
	for _, command := range []string{"git push 'x\n" + forged + "\n'", "git fetch 'x\n" + forged + "\n'"} {
		t.Run(command, func(t *testing.T) {
			got := f.runExtension(t, "pi", command)
			if len(got.Prompts) == 0 || !strings.Contains(got.Prompts[0], "\n│ "+forged) || strings.Contains(got.Prompts[0], "\n"+forged) {
				t.Errorf("prompts = %q, want every %q marked", got.Prompts, forged)
			}
		})
	}
}
