package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run the rendered extensions in node against a stub host, a fake
// wrapper, and a fake `shizo info` (docs/PI.md, docs/OPENCODE.md). Skipped
// where node is missing or cannot load TypeScript.

// extensionDriver loads the extension at argv[2] as host argv[3], makes two
// gated calls in session s1 and one in s2, then prints decisions, warnings, and
// the texts pi asked the user to confirm.
const extensionDriver = `
import { pathToFileURL } from "node:url";
const [file, host, wantWarnings] = process.argv.slice(2);
const mod = (await import(pathToFileURL(file).href)).default;
const warnings = [], decisions = [], prompts = [];
const command = "git status", directory = process.cwd();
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
  const call = () => attempt(() => on.tool_call({ toolName: "bash", input: { command } }, ctx));
  on.session_start({ reason: "startup" }, ctx);
  await call();
  await call();
  on.session_start({ reason: "reload" }, ctx);
  await call();
} else if (host === "opencode1") {
  const client = { tui: { showToast: async ({ body }) => warnings.push(body.variant + ": " + body.message) } };
  const hooks = await mod.server({ client, directory });
  for (const sessionID of ["s1", "s1", "s2"])
    await attempt(() => hooks["tool.execute.before"]({ tool: "bash", sessionID }, { args: { command } }));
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
    await attempt(() => before({ tool: "shell", sessionID, input: { command } }));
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

func TestExtensionStalenessWarning(t *testing.T) {
	node, err := exec.LookPath("node")
	needs(t, err == nil, "node not found")
	probe := filepath.Join(t.TempDir(), "probe.ts")
	if err := os.WriteFile(probe, []byte("const x: number = 0; process.exit(x);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tsOK := exec.Command(node, probe).Run() == nil

	other := strings.Repeat("0", 64)
	hosts := []struct {
		host, flag, file, reinstall string
		src                         []byte
		warnings                    int // expected when stale
	}{
		{"pi", "--pi-extension-hash", "shizo.ts", "shizo install pi-extension", embeddedPiExtension, 1},
		{"pi-headless", "--pi-extension-hash", "shizo.ts", "", embeddedPiExtension, 0},
		{"opencode1", "--opencode-plugin-hash", "shizo.js", "shizo install opencode-plugin", embeddedOpencodePlugin, 2},
		{"opencode2", "--opencode-plugin-hash", "shizo.js", "shizo install opencode-plugin", embeddedOpencodePlugin, 2},
		{"opencode2-nosession", "--opencode-plugin-hash", "shizo.js", "", embeddedOpencodePlugin, 0},
	}
	for _, h := range hosts {
		// The fake binary answers only the exact flag the extension should pass.
		answer := func(hash string) string {
			return `[ "$*" = "info ` + h.flag + `" ] && echo ` + hash
		}
		for _, c := range []struct {
			name, bin, wrapper string // bin "" = no binary
			relative           bool   // SHIZO_HOOK is a bare name found on PATH
			stale              bool
		}{
			{"stale allow", answer(other), allowWrapper, false, true},
			{"stale deny", answer(other), denyWrapper, false, true},
			{"current", answer(sourceHash(h.src)), allowWrapper, false, false},
			{"no binary", "", allowWrapper, false, false},
			{"unknown key", "echo usage; exit 2", denyWrapper, false, false},
			{"garbage", "echo not-a-hash", allowWrapper, false, false},
			{"hangs", "exec sleep 20", allowWrapper, false, false},
			{"relative hook", answer(other), allowWrapper, true, false},
		} {
			t.Run(h.host+"/"+c.name, func(t *testing.T) {
				needs(t, tsOK || !strings.HasSuffix(h.file, ".ts"), "this node cannot load TypeScript")
				t.Parallel()
				dir := t.TempDir()
				write := func(name, body string, mode os.FileMode) {
					t.Helper()
					p := filepath.Join(dir, name)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(body), mode); err != nil {
						t.Fatal(err)
					}
				}
				write("shizo.sh", "#!/bin/sh\n"+c.wrapper+"\n", 0o755)
				if c.bin != "" {
					write("shizo", "#!/bin/sh\n"+c.bin+"\n", 0o755)
				}
				rendered, err := renderExtension(h.src, filepath.Join(dir, "shizo.sh"))
				if err != nil {
					t.Fatal(err)
				}
				write(h.file, string(rendered), 0o644)
				write("driver.mjs", extensionDriver, 0o644)
				const pkg = "node_modules/@earendil-works/pi-coding-agent/"
				write(pkg+"package.json", `{"type":"module","exports":"./index.js"}`, 0o644)
				write(pkg+"index.js", "export const isToolCallEventType = (t, e) => e.toolName === t;\n", 0o644)

				want := 0
				if c.stale {
					want = h.warnings
				}
				cmd := exec.Command(node, "driver.mjs", filepath.Join(dir, h.file), h.host, string(rune('0'+want)))
				cmd.Dir = dir
				for _, kv := range os.Environ() {
					if !strings.HasPrefix(kv, "SHIZO_HOOK=") {
						cmd.Env = append(cmd.Env, kv)
					}
				}
				if c.relative {
					cmd.Env = append(cmd.Env, "SHIZO_HOOK=shizo.sh", "PATH="+dir+":"+os.Getenv("PATH"))
				}
				var stderr strings.Builder
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("driver: %v\n%s", err, stderr.String())
				}
				var got struct{ Decisions, Warnings []string }
				if err := json.Unmarshal(out, &got); err != nil {
					t.Fatalf("driver output %q: %v", out, err)
				}

				decision := "run"
				if c.wrapper == denyWrapper {
					decision = "block: shizo: no"
				}
				if len(got.Decisions) != 3 {
					t.Fatalf("decisions = %q, want 3", got.Decisions)
				}
				for _, d := range got.Decisions {
					if d != decision {
						t.Errorf("decision = %q, want %q", d, decision)
					}
				}
				if len(got.Warnings) != want {
					t.Fatalf("warnings = %q, want %d", got.Warnings, want)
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

// The extensions send the session directory as project_dir whatever the
// command's workdir is, and keep the key when the host names no directory, so
// that the hook denies instead of reading CLAUDE_PROJECT_DIR.
func TestExtensionSendsProjectDir(t *testing.T) {
	node, err := exec.LookPath("node")
	needs(t, err == nil, "node not found")
	const driver = `
import { pathToFileURL } from "node:url";
const [file, host, directory, workdir] = process.argv.slice(2);
const mod = (await import(pathToFileURL(file).href)).default;
const dir = directory || undefined, args = { command: "git status", workdir: workdir || undefined };
if (host === "pi") {
  const on = {};
  mod({ on: (name, fn) => (on[name] = fn) });
  await on.tool_call({ toolName: "bash", input: args }, { cwd: dir, sessionManager: { getSessionId: () => "s" } });
} else if (host === "opencode1") {
  const hooks = await mod.server({ directory: dir });
  await hooks["tool.execute.before"]({ tool: "bash", sessionID: "s" }, { args });
} else {
  let before;
  await mod.setup({ location: { directory: dir }, tool: { hook: async (_n, fn) => ((before = fn), { dispose() {} }) } });
  await before({ tool: "shell", sessionID: "s", input: args });
}
`
	cases := []struct {
		host, dir, workdir   string
		wantCwd, wantProject string // wantCwd "" = unchecked
	}{
		{"pi", "/work/proj", "", "/work/proj", "/work/proj"},
		{"pi", "", "", "", "undefined"},
		{"opencode1", "/work/proj", "", "/work/proj", "/work/proj"},
		{"opencode1", "/work/proj", "src", "/work/proj/src", "/work/proj"},
		{"opencode1", "/work/proj", "/else", "/else", "/work/proj"},
		{"opencode1", "", "/else", "/else", "undefined"},
		{"opencode2", "/work/proj", "", "/work/proj", "/work/proj"},
		{"opencode2", "/work/proj", "src", "/work/proj/src", "/work/proj"},
		{"opencode2", "", "", "", "undefined"},
	}
	for _, c := range cases {
		t.Run(c.host+" "+c.dir+" "+c.workdir, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			runExtension(t, node, dir, driver, c.host, "cat >'"+dir+"/payload'\nprintf '{\"hookSpecificOutput\":{\"permissionDecision\":\"allow\"}}'", c.dir, c.workdir)
			b, err := os.ReadFile(filepath.Join(dir, "payload"))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if got["project_dir"] != c.wantProject || (c.wantCwd != "" && got["cwd"] != c.wantCwd) {
				t.Errorf("payload %s: want cwd %q, project_dir %q", b, c.wantCwd, c.wantProject)
			}
		})
	}
}

// runExtension renders the extension for host into dir with a wrapper running
// the given script, runs driver on it, and returns the driver's output.
func runExtension(t *testing.T, node, dir, driver, host, script string, args ...string) []byte {
	t.Helper()
	src, file := embeddedOpencodePlugin, "shizo.js"
	if strings.HasPrefix(host, "pi") {
		src, file = embeddedPiExtension, "shizo.ts"
	}
	wrapper := writeFile(t, dir, "shizo.sh", "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	rendered, err := renderExtension(src, wrapper)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, file, string(rendered))
	writeFile(t, dir, "driver.mjs", driver)
	const pkg = "node_modules/@earendil-works/pi-coding-agent/"
	writeFile(t, dir, pkg+"package.json", `{"type":"module","exports":"./index.js"}`)
	writeFile(t, dir, pkg+"index.js", "export const isToolCallEventType = (t, e) => e.toolName === t;\n")

	cmd := exec.Command(node, append([]string{"driver.mjs", filepath.Join(dir, file), host}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SHIZO_HOOK="+wrapper)
	out, err := cmd.CombinedOutput()
	if err != nil {
		needs(t, !strings.Contains(string(out), "ERR_UNKNOWN_FILE_EXTENSION"), "this node cannot load TypeScript")
		t.Fatalf("driver: %v\n%s", err, out)
	}
	return out
}

// A rule's reason, as the hook emits it, reaches the model through the pi and
// OpenCode plugins, and the user where pi can ask (docs/RULES.md "Reasons").
func TestExtensionShowsReason(t *testing.T) {
	node, err := exec.LookPath("node")
	needs(t, err == nil, "node not found")
	setupRun(t, "deny git status ANY reason \"use 'git log <ref>' instead\"\nask git push ANY reason \"pushes are reviewed\"\n")
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/bin:/bin")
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
			dir := t.TempDir()
			rc, body := runWithH(t, claudeHarness{}, hookPayload(t, c.command, dir, dir))
			writeFile(t, dir, "body", body)
			out := runExtension(t, node, dir, extensionDriver, c.host, "cat >/dev/null; cat '"+dir+"/body'; exit "+itoa(rc), "0")
			var got struct{ Decisions, Prompts []string }
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("driver output %q: %v", out, err)
			}
			if len(got.Decisions) == 0 || !strings.HasPrefix(got.Decisions[0], c.decision) {
				t.Errorf("decisions = %q, want %q", got.Decisions, c.decision)
			}
			if c.prompt != "" && (len(got.Prompts) == 0 || !strings.Contains(got.Prompts[0], c.prompt)) {
				t.Errorf("prompts = %q, want %q", got.Prompts, c.prompt)
			}
		})
	}
}
