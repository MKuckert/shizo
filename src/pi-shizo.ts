// shizo permission extension for the pi coding agent (docs/PI.md).
// Routes every bash tool call through the shizo.sh hook wrapper: allow and deny
// are enforced; ask and "no decision" fall back to a user confirm. Fail-closed:
// any wrapper failure, unparseable output, or confirm-less (headless) ask blocks.
import { execFile, spawn } from "node:child_process";
import * as path from "node:path";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";

// `shizo install pi-extension` substitutes the wrapper path it materialized
// for __SHIZO_WRAPPER__ (docs/PI.md); SHIZO_HOOK still overrides at runtime.
const HOOK = process.env.SHIZO_HOOK ?? "__SHIZO_WRAPPER__";

// `shizo install pi-extension` also stamps the sha256 of the source this copy was
// rendered from; `shizo info` reports the hash of the source built into the
// installed binary (docs/PI.md).
const SOURCE = "__SHIZO_SOURCE__";
const HASH = /^[0-9a-f]{64}$/;
const STALE =
  "shizo: this extension is out of date — re-run `shizo install pi-extension` (add --global for a global install) and restart pi";

type Call = { command: string; cwd: string; projectDir: string; sessionId: string };
type Verdict = { kind: "allow" | "deny" | "ask" | "none"; reason: string };

// Mirrors the hook contract (docs/CLAUDE_CODE_HOOKS.md): exit 0 + decision JSON
// (allow/ask), exit 2 + deny JSON, exit 0 + empty stdout (defer). Else deny.
function runHook({ command, cwd, projectDir, sessionId }: Call): Promise<Verdict> {
  return new Promise((resolve) => {
    const fail = (reason: string) => resolve({ kind: "deny", reason });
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
        session_id: sessionId,
      }),
    );
  });
}

// Compares SOURCE with the binary next to the wrapper. Advisory only: anything
// but a definite mismatch — no binary, one without this key, a timeout, an
// unrendered source — is "not stale". A non-absolute HOOK is skipped, since its
// sibling would resolve to a project-controlled ./shizo.
function isStale(): Promise<boolean> {
  return new Promise((resolve) => {
    if (!HASH.test(SOURCE) || !path.isAbsolute(HOOK)) return resolve(false);
    const bin = path.join(path.dirname(HOOK), "shizo");
    execFile(bin, ["info", "--pi-extension-hash"], { timeout: 5000 }, (err, stdout) => {
      const want = String(stdout).trim();
      resolve(!err && HASH.test(want) && want !== SOURCE);
    });
  });
}

export default function (pi: ExtensionAPI) {
  // Once per session (/reload continues one), never awaited, no part in the
  // gate decision. Without a UI there is nobody to warn.
  pi.on("session_start", (event, ctx) => {
    if (event.reason === "reload" || !ctx.hasUI) return;
    isStale()
      .then((stale) => {
        if (stale) ctx.ui.notify(STALE, "warning");
      })
      .catch(() => {}); // e.g. ctx went stale: the session was replaced
  });

  pi.on("tool_call", async (event, ctx) => {
    if (!isToolCallEventType("bash", event)) return;

    // pi runs every command in the fixed session directory. String() keeps
    // project_dir in the payload if it is ever missing, so the hook denies.
    const dir = String(ctx.cwd);
    const v = await runHook({
      command: event.input.command,
      cwd: dir,
      projectDir: dir,
      sessionId: ctx.sessionManager.getSessionId(),
    });
    if (v.kind === "allow") return;
    if (v.kind === "deny") return { block: true, reason: `shizo: ${v.reason}` };

    // ask / no decision → user confirm; headless has nobody to ask.
    if (!ctx.hasUI) return { block: true, reason: `shizo: needs confirmation (${v.reason}); no UI` };
    // Reason first: in a long chain it names the segments that need approval,
    // which would otherwise sit below (or be cut off after) the full command.
    const ok = await ctx.ui.confirm(
      "shizo: allow this command?",
      `Needs approval — ${v.reason}\n\n${event.input.command}`,
    );
    if (!ok) return { block: true, reason: "shizo: declined by user" };
  });
}
