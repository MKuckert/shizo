#!/usr/bin/env bash
# VERSION 4
set -euo pipefail

SELF="$(basename "$0")"

resolve_script_dir() {
  local src dir target hops
  src="$0"
  hops=0
  while [[ -L "$src" ]]; do
    hops=$((hops + 1))
    if [[ "$hops" -gt 40 ]]; then
      echo "$SELF: symlink resolution exceeded 40 hops (possible cycle) for '$0'" >&2
      exit 1
    fi
    dir="$(cd -P "$(dirname "$src")" && pwd)"
    target="$(readlink "$src")"
    case "$target" in
      /*) src="$target" ;;
      *) src="$dir/$target" ;;
    esac
  done
  cd -P "$(dirname "$src")" && pwd
}

WORKSPACE="$(resolve_script_dir)"
DEFAULTS_FILE="${DEFAULTS_FILE:-$WORKSPACE/.sandbox/defaults.sh}"

if [[ ! -f "$DEFAULTS_FILE" ]]; then
  echo "missing defaults file $DEFAULTS_FILE"
  exit 1
fi

source "$DEFAULTS_FILE"
SANDBOX_COMMAND="${SANDBOX_COMMAND:-}"
if [[ "$SANDBOX_COMMAND" = "" ]]; then
  echo "missing 'SANDBOX_COMMAND' in $DEFAULTS_FILE"
  exit 2
fi

if [[ $# -eq 0 || "${1:-}" == -* ]]; then
    set -- ${SANDBOX_COMMAND_DEFAULTS[@]+"${SANDBOX_COMMAND_DEFAULTS[@]}"} "$@"
fi

if [[ "${1:-}" == "$SANDBOX_COMMAND" ]]; then
    shift
fi

"$WORKSPACE/.sandbox/start.sh" $SANDBOX_COMMAND "$@"
