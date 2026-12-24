#!/bin/sh
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
log="$HOME/.shizo/logs"
mkdir -p "$log" 2>/dev/null

# A redirection failure on the special built-in `:` exits a POSIX shell, hence the
# subshell.
if ! ( : >>"$log/shizo.log" ) 2>/dev/null; then
  printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"shizo: log directory %s is not writable, so decisions cannot be logged. Add a nono write grant for it (or fix its permissions). Refusing to run unlogged."}}' "$log"
  exit 2
fi

input=$(cat)
[ -n "$SHIZO_DEBUG" ] && printf '%s\n' "$input" >>"$log/stdin.log" 2>/dev/null
out=$(printf '%s' "$input" | "$dir/shizo" hook pretooluse 2>>"$log/shizo.log")
rc=$?

case "$rc:$out" in
  0:defer)
    ;;
  0:\{*)
    printf '%s' "$out"
    ;;
  2:\{*)
    printf '%s' "$out"
    exit 2
    ;;
  *)
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"shizo failed (exit %s)"}}' "$rc"
    exit 2
    ;;
esac
exit 0
