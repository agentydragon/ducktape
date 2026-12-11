#!/usr/bin/env bash
set -euo pipefail

runner="$(rlocation "$1")"
shift
resolved=()
for path in "$@"; do
  if [[ "$path" == "auto" || "$path" == "-" ]]; then
    resolved+=("$path")
  else
    resolved+=("$(rlocation "$path")")
  fi
done
exec "$runner" "${resolved[@]}"
