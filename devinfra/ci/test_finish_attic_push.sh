#!/usr/bin/env bash
set -euo pipefail

script="$(rlocation "$1")"
export RUNNER_TEMP="$TEST_TMPDIR"
printf '%s\n' /nix/store/first /nix/store/second >"$RUNNER_TEMP/attic-new-paths"

attic() {
  [[ "$*" == 'push --jobs 1 --stdin ducktape:main' ]] || return 41
  echo push >>"$RUNNER_TEMP/calls"
  cmp - "$RUNNER_TEMP/attic-new-paths" || return 42
  if [[ -f "$RUNNER_TEMP/retried" ]]; then
    return "$retry_exit"
  fi
  echo "Error: HTTP 503 Service Unavailable" >&2
  echo "$terminal" >&2
  return "$first_exit"
}
sleep() {
  [[ "$*" == 10 ]] || return 43
  touch "$RUNNER_TEMP/retried"
}
export -f attic sleep

check_push() {
  export first_exit="$1" terminal="$2" retry_exit="$3"
  local status=0
  : >"$RUNNER_TEMP/calls"
  rm -f "$RUNNER_TEMP/retried"
  bash "$script" || status=$?
  [[ "$status" == "$4" && "$(wc -l <"$RUNNER_TEMP/calls")" == "$5" ]]
}

check_push 0 'Done' 0 0 1
check_push 1 'Error: HTTP 503 Service Unavailable: upstream connect error' 0 0 2
check_push 1 'Error: HTTP 502 Bad Gateway' 9 9 2
check_push 1 'Error: HTTP 504 Gateway Timeout' 0 0 2
check_push 7 'Error: HTTP 403 Forbidden' 0 7 1
check_push 2 'Error: invalid store path' 0 2 1
