// shizo permission plugin for the OpenCode agent (docs/OPENCODE.md).
// Routes every shell tool call through the shizo.sh hook wrapper. deny and ask
// are enforced by failing the call: OpenCode's permission defaults are
// permissive (most permissions default to "allow"), so an ask that fell through
// would run unconfirmed on a stock install, and this hook has no prompt of its
// own. allow and the automode deferral fall through to OpenCode's permission
// flow, which still applies. Fail-closed: any wrapper failure or unparseable
// output blocks the call.
//
// One file serves both OpenCode plugin generations: 2.x (V2) loads the
// default export's setup() and registers a tool hook, 1.x (V1) loads the
// default export's server() and receives a hook table. Both block by throwing
// from the before-hook.
"use strict";

const { execFile, spawn } = require("node:child_process");
const os = require("node:os");
const path = require("node:path");

// `shizo install opencode-plugin` substitutes the wrapper path it materialized
// for __SHIZO_WRAPPER__ (docs/OPENCODE.md); SHIZO_HOOK still overrides at runtime.
const HOOK = process.env.SHIZO_HOOK ?? "__SHIZO_WRAPPER__";

// `shizo install opencode-plugin` also stamps the sha256 of the source this copy was
// rendered from; `shizo info` reports the hash of the source built into the
// installed binary (docs/OPENCODE.md).
const SOURCE = "__SHIZO_SOURCE__";
const HASH = /^[0-9a-f]{64}$/;
const STALE =
  "shizo: this plugin is out of date — re-run `shizo install opencode-plugin` (add --global for a global install) and restart OpenCode";

// OpenCode expands a leading ~ in workdir to the home directory before resolving
// it (packages/core/src/file-access.ts resolvePath); path.resolve would treat it
// literally and check paths against the wrong directory. Other forms resolve as usual.
function resolveWorkdir(base, workdir) {
  const w = String(workdir);
  const expanded = w === "~" ? os.homedir() : w.startsWith("~/") ? path.join(os.homedir(), w.slice(2)) : w;
  return path.resolve(base, expanded);
}

// Mirrors the hook contract (docs/CLAUDE_CODE_HOOKS.md): exit 0 + decision JSON
// (allow/ask), exit 2 + deny JSON, exit 0 + empty stdout (defer). Else deny.
// Named fields: swapping cwd and projectDir would select the wrong rules.
function runHook({ command, cwd, projectDir, sessionID }) {
  return new Promise((resolve) => {
    const fail = (reason) => resolve({ kind: "deny", reason });
    const child = spawn(HOOK, [], { stdio: ["pipe", "pipe", "ignore"] });
    let out = "";
    child.stdout.on("data", (d) => (out += d));
    child.on("error", (e) => fail(`shizo hook failed to start: ${e.message}`));
    child.on("close", (code) => {
      if (code === 0 && out.trim() === "") return resolve({ kind: "none", reason: "no decision" });
      try {
        const h = JSON.parse(out).hookSpecificOutput;
        const kind = h?.permissionDecision;
        const reason = String(h?.permissionDecisionReason ?? "");
        if (code === 0 && (kind === "allow" || kind === "ask")) return resolve({ kind, reason });
        if (code === 2 && kind === "deny") return resolve({ kind, reason });
      } catch {}
      fail(`shizo hook gave unusable output (exit ${code})`);
    });
    child.stdin.on("error", () => {}); // surfaced via close
    child.stdin.end(
      JSON.stringify({
        hook_event_name: "PreToolUse",
        tool_name: "Bash",
        tool_input: { command },
        cwd,
        project_dir: projectDir,
        session_id: sessionID,
      }),
    );
  });
}

// deny and ask both block: OpenCode's permission defaults are permissive, so
// an ask that fell through would run unconfirmed on a stock install, and this
// hook has no confirm prompt of its own (docs/OPENCODE.md). allow and the
// automode deferral fall through to OpenCode's permission flow, which still
// applies. A missing or blank command is left to OpenCode's own input
// validation.
async function decide(call) {
  if (typeof call.command !== "string" || call.command.trim() === "") return;
  const v = await runHook(call);
  if (v.kind === "deny") throw new Error(`shizo: ${v.reason}`);
  if (v.kind === "ask") {
    throw new Error(
      `shizo: ${v.reason || "asked for confirmation"} — OpenCode's permission defaults may not prompt, so the call is blocked instead. Allow it in a shizo rule to run without blocking.`
    );
  }
}

// Compares SOURCE with the binary next to the wrapper. Advisory only: anything
// but a definite mismatch — no binary, one without this key, a timeout, an
// unrendered source — is "not stale". A non-absolute HOOK is skipped, since its
// sibling would resolve to a project-controlled ./shizo.
function isStale() {
  return new Promise((resolve) => {
    if (!HASH.test(SOURCE) || !path.isAbsolute(HOOK)) return resolve(false);
    const bin = path.join(path.dirname(HOOK), "shizo");
    execFile(bin, ["info", "--opencode-plugin-hash"], { timeout: 5000 }, (err, stdout) => {
      const want = String(stdout).trim();
      resolve(!err && HASH.test(want) && want !== SOURCE);
    });
  });
}

// Checks once per session and passes the warning to show. Never throws and is
// never awaited; callers run it after decide() has settled, so it has no part
// in the gate decision.
const checked = new Set();
function warnIfStale(sessionId, show) {
  if (checked.has(sessionId)) return;
  checked.add(sessionId);
  isStale()
    .then((stale) => (stale ? show(STALE) : undefined))
    .catch(() => {});
}

module.exports = {
  id: "shizo",

  // OpenCode 2.x (V2) plugin: setup registers a tool hook; throwing in
  // execute.before fails that call alone. The shell tool is named "shell".
  async setup(ctx) {
    const reg = await ctx.tool.hook("execute.before", async (event) => {
      if (event.tool !== "shell") return;
      const input = event.input || {};
      const base = String(ctx.location.directory);
      const cwd = input.workdir ? resolveWorkdir(base, input.workdir) : base;
      const sessionID = String(event.sessionID ?? "");
      try {
        await decide({ command: input.command, cwd, projectDir: base, sessionID });
      } finally {
        // 2.x server plugins have no toast; a synthetic message is listed in
        // the session when it has a description. resume: false starts no turn.
        warnIfStale(sessionID, (text) =>
          ctx.session.synthetic({ sessionID, text, description: text, resume: false })
        );
      }
    });
    return () => reg.dispose();
  },

  // OpenCode 1.x (V1) plugin: server returns the hook table; throwing in
  // tool.execute.before fails the call. The shell tool is named "bash"
  // (renamed to "shell" in 2.0).
  async server(input) {
    return {
      "tool.execute.before": async (hookInput, output) => {
        if (hookInput.tool !== "bash") return;
        const args = output && output.args ? output.args : {};
        const base = String(input.directory);
        const cwd = args.workdir ? resolveWorkdir(base, args.workdir) : base;
        const sessionID = String(hookInput.sessionID ?? "");
        try {
          await decide({ command: args.command, cwd, projectDir: base, sessionID });
        } finally {
          warnIfStale(sessionID, (message) =>
            input.client.tui.showToast({ body: { message, variant: "warning", duration: 10000 } })
          );
        }
      },
    };
  },
};
