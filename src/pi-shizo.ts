import { execFile, spawn } from "node:child_process";
import * as path from "node:path";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";

const HOOK = process.env.SHIZO_HOOK ?? "__SHIZO_WRAPPER__";

const SOURCE = "__SHIZO_SOURCE__";
const HASH = /^[0-9a-f]{64}$/;
const STALE =
  "shizo: this extension is out of date — re-run `shizo install pi-extension` (add --global for a global install) and restart pi";

type Call = { command: string; cwd: string; projectDir: string; sessionId: string };
type Verdict = { kind: "allow" | "deny" | "ask" | "none"; reason: string };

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
    child.stdin.on("error", () => {}); // Node reports an early exit here as EPIPE; close decides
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

// The dirname of a bare or relative HOOK would make this run a project-controlled
// ./shizo.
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

function markAgentText(text: string): string {
  return text
    .replace(/[\p{Zl}\p{Zp}]|[^\n\t\P{C}]/gu, (c) => `\\u{${c.codePointAt(0)!.toString(16)}}`)
    .replaceAll("\n", "\n│ ");
}

function addHint({ kind, reason }: Verdict, command: string): string {
  if (kind === "ask" && !reason.includes("no rule matches: ")) return "";
  const pasteable = !/^-|['\\\p{C}\p{Zl}\p{Zp}]/u.test(command);
  return (
    "To allow it from now on, run this in the project directory, outside the sandbox:\n" +
    `shizo add '${pasteable ? command : "<command>"}'\n\n`
  );
}

export default function (pi: ExtensionAPI) {
  pi.on("session_start", (event, ctx) => {
    if (event.reason === "reload" || !ctx.hasUI) return;
    isStale()
      .then((stale) => {
        if (stale) ctx.ui.notify(STALE, "warning");
      })
      .catch(() => {}); // pi's ctx throws once the session was replaced
  });

  pi.on("tool_call", async (event, ctx) => {
    if (!isToolCallEventType("bash", event)) return;

    // pi runs every command in the fixed session directory (docs/PI.md).
    // JSON.stringify drops an undefined project_dir; String() makes the hook deny it.
    const dir = String(ctx.cwd);
    const v = await runHook({
      command: event.input.command,
      cwd: dir,
      projectDir: dir,
      sessionId: ctx.sessionManager.getSessionId(),
    });
    if (v.kind === "allow") return;
    if (v.kind === "deny") return { block: true, reason: `shizo: ${v.reason}` };

    if (!ctx.hasUI) return { block: true, reason: `shizo: needs confirmation (${v.reason}); no UI` };
    const ok = await ctx.ui.confirm(
      "shizo: allow this command?",
      `Needs approval — ${markAgentText(v.reason)}\n\n${addHint(v, event.input.command)}│ ${markAgentText(event.input.command)}`,
    );
    if (!ok) return { block: true, reason: "shizo: declined by user" };
  });
}
