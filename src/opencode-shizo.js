"use strict";

const { execFile, spawn } = require("node:child_process");
const os = require("node:os");
const path = require("node:path");

const HOOK = process.env.SHIZO_HOOK ?? "__SHIZO_WRAPPER__";

const SOURCE = "__SHIZO_SOURCE__";
const HASH = /^[0-9a-f]{64}$/;
const STALE =
  "shizo: this plugin is out of date — re-run `shizo install opencode-plugin` (add --global for a global install) and restart OpenCode";

// OpenCode expands a leading ~ in workdir to the home directory
// (packages/core/src/file-access.ts resolvePath); path.resolve does not.
function resolveWorkdir(base, workdir) {
  const w = String(workdir);
  const expanded = w === "~" ? os.homedir() : w.startsWith("~/") ? path.join(os.homedir(), w.slice(2)) : w;
  return path.resolve(base, expanded);
}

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
    child.stdin.on("error", () => {}); // Node reports an early exit here as EPIPE; close decides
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

// The dirname of a bare or relative HOOK would make this run a project-controlled
// ./shizo.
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

  // OpenCode 2.x; its shell tool is named "shell" (docs/OPENCODE.md).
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
        // 2.x server plugins have no toast; a synthetic message is listed in the
        // session, and resume: false starts no turn (docs/OPENCODE.md).
        warnIfStale(sessionID, (text) =>
          ctx.session.synthetic({ sessionID, text, description: text, resume: false })
        );
      }
    });
    return () => reg.dispose();
  },

  // OpenCode 1.x; its shell tool is named "bash" (docs/OPENCODE.md).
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
