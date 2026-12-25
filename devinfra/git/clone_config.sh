#!/usr/bin/env bash
# The Nix package defines branches and tag_opt before including this file.
usage() {
  printf 'Usage: ducktape-clone-config {check|apply|apply-if-present} [directory]\n' >&2
  exit 2
}

[[ $# -ge 1 && $# -le 2 ]] || usage
if ! declare -p branches >/dev/null 2>&1 || [[ ${#branches[@]} -eq 0 || -z ${tag_opt:-} ]]; then
  printf 'Run the packaged ducktape-clone-config command, which provides the policy.\n' >&2
  exit 2
fi
action=$1
repo=${2:-.}
[[ $action == check || $action == apply || $action == apply-if-present ]] || usage

if [[ $action == apply-if-present ]]; then
  if [[ ! -d $repo ]]; then
    printf 'Ducktape clone not present: %s\n' "$repo" >&2
    exit 0
  fi
  action=apply
fi

if ! git -C "$repo" rev-parse --show-toplevel >/dev/null 2>&1; then
  printf 'Not a Git worktree: %s\n' "$repo" >&2
  exit 2
fi

# Read the stored URL, not get-url's rewritten value. Never configure another
# project just because it happens to have an origin remote.
mapfile -t urls < <(git -C "$repo" config --local --get-all remote.origin.url || :)
if [[ ${#urls[@]} != 1 ]]; then
  printf 'Expected exactly one local origin URL in %s\n' "$repo" >&2
  exit 2
fi
case ${urls[0]} in
  git@github.com:agentydragon/ducktape | git@github.com:agentydragon/ducktape.git | \
    ssh://git@github.com/agentydragon/ducktape | ssh://git@github.com/agentydragon/ducktape.git | \
    https://github.com/agentydragon/ducktape | https://github.com/agentydragon/ducktape.git) ;;
  *)
    printf 'Not a Ducktape GitHub origin: %s\n' "${urls[0]}" >&2
    exit 2
    ;;
esac

expected=()
for branch in "${branches[@]}"; do
  expected+=("+refs/heads/$branch:refs/remotes/origin/$branch")
done

matches_policy() {
  [[ $(git -C "$repo" config --get remote.origin.tagOpt) == "$tag_opt" ]] || return 1
  local -a actual
  mapfile -t actual < <(git -C "$repo" config --get-all remote.origin.fetch || :)
  [[ ${#actual[@]} -eq ${#expected[@]} ]] || return 1
  local i
  for i in "${!expected[@]}"; do
    [[ ${actual[$i]} == "${expected[$i]}" ]] || return 1
  done
}

if matches_policy; then
  exit 0
fi

if [[ $action == check ]]; then
  printf 'Ducktape clone fetch policy differs in %s.\nCurrent rules:\n' "$repo" >&2
  git -C "$repo" config --show-origin --get-regexp '^remote\.origin\.(fetch|tagopt)$' >&2 || :
  printf 'Recommended rules:\n' >&2
  printf '  remote.origin.tagOpt %s\n' "$tag_opt" >&2
  printf '  remote.origin.fetch %s\n' "${expected[@]}" >&2
  printf 'Run: ducktape-clone-config apply %q\n' "$repo" >&2
  exit 1
fi

git -C "$repo" remote set-branches origin "${branches[@]}"
git -C "$repo" config --local --replace-all remote.origin.tagOpt "$tag_opt"
if ! matches_policy; then
  printf 'Fetch policy still differs in %s; inspect remote.origin.fetch and remote.origin.tagOpt with git config --show-origin.\n' "$repo" >&2
  exit 1
fi
printf 'Configured Ducktape fetch policy in %s\n' "$repo"
