#!/usr/bin/env bash
set -euo pipefail

max_attempts=4
attempt=1
pin_file=nix/artifact-pins.json
remote_ref=refs/heads/devel

git config user.name "${APP_SLUG}[bot]"
git config user.email "${APP_USER_ID}+${APP_SLUG}[bot]@users.noreply.github.com"

while ((attempt <= max_attempts)); do
  git fetch --no-tags origin devel
  git reset --hard FETCH_HEAD
  source_commit=$(git rev-parse HEAD)

  output_dir="${RUNNER_TEMP:-${TMPDIR:-/tmp}}"
  attempt_output="$output_dir/sync-pins-output-$attempt"
  : >"$attempt_output"
  GITHUB_OUTPUT="$attempt_output" uv run devinfra/ci/sync_pins.py --source-commit "$source_commit"

  if git diff --quiet -- "$pin_file"; then
    changed=false
  else
    changed=true
  fi

  current_commit=$(git ls-remote origin "$remote_ref" | cut -f1)
  if [[ "$current_commit" != "$source_commit" ]]; then
    printf 'devel advanced during pin sync from %s to %s\n' "$source_commit" "$current_commit"
    attempt=$((attempt + 1))
    continue
  fi

  if [[ "$changed" == false ]]; then
    printf 'No pin changes from %s\n' "$source_commit"
    exit 0
  fi

  updated=$(sed -n 's/^updated=//p' "$attempt_output" | tail -n 1)
  if [[ -z "$updated" ]]; then
    printf 'Pin file changed without a package update summary\n' >&2
    exit 1
  fi
  git add -- "$pin_file"
  git commit -m "chore: sync artifact pins ($updated)"

  push_url="https://x-access-token:${APP_TOKEN}@github.com/${GITHUB_REPOSITORY}.git"
  safe_push_url="https://github.com/${GITHUB_REPOSITORY}.git"
  # actions/checkout stores its token in includeIf config, which takes priority
  # over the App credential. Remove those includes before the authenticated push.
  for key in $(git config --local --name-only --get-regexp '^includeif\.gitdir:.*\.path$' || true); do
    git config --local --unset-all "$key"
  done

  if push_output=$(git push --porcelain "$push_url" "HEAD:$remote_ref" 2>&1); then
    safe_push_output=${push_output//"$push_url"/"$safe_push_url"}
    safe_push_output=${safe_push_output//"$APP_TOKEN"/[REDACTED]}
    printf '%s\n' "$safe_push_output"
    printf 'Updated pins for %s\n' "$source_commit"
    exit 0
  fi

  safe_push_output=${push_output//"$push_url"/"$safe_push_url"}
  safe_push_output=${safe_push_output//"$APP_TOKEN"/[REDACTED]}
  printf '%s\n' "$safe_push_output" >&2
  current_commit=$(git ls-remote origin "$remote_ref" | cut -f1)
  stale_push_rejection=false
  if grep -Eq '^![[:space:]].*\[rejected\][[:space:]]+\((fetch first|non-fast-forward)\)' <<<"$push_output"; then
    stale_push_rejection=true
  elif grep -Eq '^![[:space:]].*\[remote rejected\][[:space:]]+\(failed to update ref\)' <<<"$push_output" \
    && grep -Eq "cannot lock ref 'refs/heads/devel': is at [[:xdigit:]]+ but expected [[:xdigit:]]+" <<<"$push_output"; then
    stale_push_rejection=true
  fi

  if [[ "$current_commit" != "$source_commit" && "$stale_push_rejection" == true ]]; then
    printf 'devel advanced during pin push from %s to %s\n' "$source_commit" "$current_commit"
    attempt=$((attempt + 1))
    continue
  fi

  printf 'Pin push failed without a confirmed devel advance\n' >&2
  exit 1
done

printf 'devel kept advancing during %d pin-sync attempts\n' "$max_attempts" >&2
exit 1
