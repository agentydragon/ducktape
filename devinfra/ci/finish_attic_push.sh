#!/usr/bin/env bash
# Push the same immutable store paths again only on an upstream gateway failure.
# Attic checks which paths are missing on each push, including after a partial upload.
set -euo pipefail

paths="$RUNNER_TEMP/attic-new-paths"
log="$RUNNER_TEMP/attic-push.log"
if attic push --jobs 1 --stdin ducktape:main <"$paths" 2>&1 | tee "$log"; then
  exit 0
else
  statuses=("${PIPESTATUS[@]}")
  if ((statuses[1] != 0)); then
    exit "${statuses[1]}"
  fi
fi

# The watcher and individual paths can emit unrelated diagnostics. Match only
# the client's terminal error from this push.
if ! tail -n 1 "$log" | grep -Eq '^Error: HTTP 50[234] '; then
  exit "${statuses[0]}"
fi

echo "::warning::Attic gateway failure. Retrying the remaining paths once in 10 seconds."
sleep 10
attic push --jobs 1 --stdin ducktape:main <"$paths"
