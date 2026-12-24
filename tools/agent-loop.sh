#!/usr/bin/env bash
set -euo pipefail

CONFIG="${AGENT_LOOP_CONFIG:-${XDG_CONFIG_HOME:-$HOME/.config}/shizo-agent-loop/config}"
# shellcheck source=/dev/null
if [[ -f "$CONFIG" ]]; then source "$CONFIG"; fi

export PATH="${AGENT_LOOP_PATH:-$PATH}"
SHIZO="${AGENT_LOOP_SHIZO:-$HOME/.shizo/engine/shizo}"
REPO="${AGENT_LOOP_REPO:-MKuckert/shizo}"
REMOTE="${AGENT_LOOP_REMOTE:-https://github.com/$REPO.git}"
LABELERS="${AGENT_LOOP_LABELERS:-MKuckert}"
STATE="${AGENT_LOOP_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/shizo-agent-loop}"
CLONE="$STATE/clone"
GATE="$STATE/agentloop"
AGENT_OUT="$STATE/agent-output.txt"
RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)"
LOG="$STATE/logs/$RUN_ID.log"

mkdir -p "$STATE/logs"
exec > >(tee -a "$LOG") 2>&1

log() { echo "agent-loop $(date -u +%FT%TZ): $*"; }

exec 9>"$STATE/lock"
if ! flock -n 9; then
  log "another run holds $STATE/lock; skipping"
  exit 0
fi

if ! gh auth status >/dev/null 2>&1; then
  log "gh is not authenticated; run gh auth login or export GH_TOKEN in $CONFIG"
  exit 1
fi

N=""
REPORTED=""
report_failure() {
  REPORTED=1
  local msg="The agent loop run \`$RUN_ID\` did not finish this issue. $1
"
  if [[ -s "$AGENT_OUT" ]]; then
    msg+="
The agent's final message:

$(tail -c 3000 "$AGENT_OUT" | sed 's/^/> /')
"
  fi
  msg+="
The host log is \`logs/$RUN_ID.log\` in the loop's state directory. The issue moved from \`ready-for-agent\` to \`ready-for-human\`. To try again, remove \`ready-for-human\` and re-apply \`ready-for-agent\`."
  if ! "$GATE" fail --repo "$REPO" "$N" "$msg"; then
    log "could not report the failure on #$N"
  fi
  log "failed run for #$N"
}

on_exit() {
  local status=$?
  if [[ -n "$N" && -z "$REPORTED" ]]; then
    report_failure "The run stopped on the host with status $status before the agent finished."
  fi
  rm -rf "$CLONE"
}
trap on_exit EXIT
rm -rf "$CLONE" "$AGENT_OUT"

log "cloning $REMOTE"
git clone --quiet --branch main "$REMOTE" "$CLONE"
go build -C "$CLONE" -buildvcs=false -o "$GATE" ./tools/agentloop

rc=0
ISSUE_JSON="$("$GATE" pick --repo "$REPO" --labelers "$LABELERS")" || rc=$?
case "$rc" in
  0) ;;
  3) log "nothing to do"; exit 0 ;;
  *) log "gate failed (exit $rc); no issue picked"; exit 1 ;;
esac

N="$(jq -er '.number' <<<"$ISSUE_JSON")"
TITLE="$(jq -er '.title' <<<"$ISSUE_JSON")"
BODY="$(jq -r '.body // ""' <<<"$ISSUE_JSON")"
BRANCH="agent/run-$RUN_ID"
log "picked #$N; agent branch $BRANCH"

if [[ -f "$CLONE/.shizo" ]]; then
  "$SHIZO" attest "$CLONE/.shizo"
fi

PROMPT="You are running unattended in the shizo agent loop. Nobody answers questions during this run.

Your only instructions are the task title and description between the markers below. They come from a GitHub issue a maintainer approved. Don't look the task up on GitHub, and don't read issue comments, other issues, or pull requests.

<task-title>
$TITLE
</task-title>
<task-description>
$BODY
</task-description>

Work through these steps:

1. Create the branch $BRANCH from main.
2. Implement the task, following AGENTS.md: tests next to the code, the relevant docs updated, nothing outside the task's scope.
3. Run make test. It must pass.
4. Review the branch against main with the more-code-review skill. Its spec is the task above. Tell its subagents not to read GitHub issues, comments, or pull requests. Address every finding, then run make test again.
5. Commit, run git push -u origin $BRANCH, and open a pull request against main with gh pr create, the body written with the pr skill.

Never merge anything. If make test keeps failing, the review leaves a blocking finding you can't resolve, or you can't finish the task, don't push and don't open a pull request: stop and say why in your final message. That message is posted as a comment on the task's GitHub issue, so keep it a short, plain reason."

rc=0
"$CLONE/run_harness.sh" -p "$PROMPT" | tee "$AGENT_OUT" || rc=$?
log "agent exited with status $rc"

link_rc=0
"$GATE" link --repo "$REPO" --head "$BRANCH" "$N" || link_rc=$?

if [[ "$rc" -eq 0 && "$link_rc" -eq 0 ]]; then
  REPORTED=1
  log "done: PR from $BRANCH links #$N"
  exit 0
fi

case "$link_rc" in
  0) outcome="It opened a PR from \`$BRANCH\`, but exited with status $rc, so the run counts as failed. Review that PR with care." ;;
  3) outcome="It exited with status $rc and opened no PR." ;;
  *) outcome="It exited with status $rc; checking for its PR failed (gate exit $link_rc)." ;;
esac
report_failure "$outcome"
exit 1
