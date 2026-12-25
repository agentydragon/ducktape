#!/usr/bin/env bash
set -euo pipefail

script=$(rlocation "$1")
root=$TEST_TMPDIR/clone-policy
mkdir -p "$root"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid

config() {
  bash -c 'script=$1; shift; branches=(devel); tag_opt=--no-tags; source "$script" "$@"' _ "$script" "$@"
}

# The source needs the policy supplied by the Nix package.
if bash "$script" check "$root"; then
  echo 'Unconfigured source unexpectedly accepted' >&2
  exit 1
fi

# Activation may reference a clone that has not been created yet.
output=$(config apply-if-present "$root/missing" 2>&1)
[[ $output == "Ducktape clone not present: $root/missing" ]]
[[ ! -e $root/missing ]]
for action in check apply; do
  if config "$action" "$root/missing"; then
    echo "$action unexpectedly accepted a missing clone" >&2
    exit 1
  fi
done

git init -q --bare --initial-branch=devel "$root/origin.git"
git init -q --initial-branch=devel "$root/writer"
git -C "$root/writer" commit -q --allow-empty -m initial
git -C "$root/writer" remote add origin "$root/origin.git"
git -C "$root/writer" push -q origin devel HEAD:refs/heads/topic/old
git clone -q "$root/origin.git" "$root/clone"
git -C "$root/clone" tag release/existing
git -C "$root/clone" remote set-url origin https://github.com/agentydragon/ducktape.git

if config check "$root/clone"; then
  echo 'Wildcard fetch unexpectedly passed check' >&2
  exit 1
fi
config apply-if-present "$root/clone"
config check "$root/clone"
[[ $(git -C "$root/clone" config --local --get-all remote.origin.fetch) == '+refs/heads/devel:refs/remotes/origin/devel' ]]
git -C "$root/clone" show-ref --verify --quiet refs/remotes/origin/topic/old

# A clone with the previous branch-only policy needs an update too.
git -C "$root/clone" config --unset remote.origin.tagOpt
if config check "$root/clone"; then
  echo 'Missing tag policy unexpectedly passed check' >&2
  exit 1
fi
config apply "$root/clone"
[[ $(git -C "$root/clone" config --get remote.origin.tagOpt) == --no-tags ]]
git -C "$root/clone" show-ref --verify --quiet refs/tags/release/existing

# Advance devel with a release tag pointing at the new commit.
git -C "$root/writer" commit -q --allow-empty -m next
git -C "$root/writer" push -q origin devel HEAD:refs/heads/topic/new HEAD:refs/heads/release/new HEAD:refs/tags/release/new
git -C "$root/clone" remote set-url origin "$root/origin.git"
git -C "$root/clone" fetch -q origin
[[ $(git -C "$root/clone" rev-parse origin/devel) == "$(git -C "$root/writer" rev-parse devel)" ]]
for ref in refs/remotes/origin/topic/new refs/remotes/origin/release/new refs/tags/release/new; do
  if git -C "$root/clone" show-ref --verify --quiet "$ref"; then
    echo "Unexpectedly fetched $ref" >&2
    exit 1
  fi
done
git -C "$root/clone" fetch -q origin tag release/new
git -C "$root/clone" show-ref --verify --quiet refs/tags/release/new
git -C "$root/clone" remote set-url origin https://github.com/agentydragon/ducktape.git

git -C "$root/clone" worktree add -q -b other "$root/worktree"
config check "$root/worktree"
config apply "$root/worktree"

# A global include can add a wildcard despite the local policy.
printf '[remote "origin"]\n fetch = +refs/heads/*:refs/remotes/origin/*\n' >"$root/global"
export GIT_CONFIG_GLOBAL=$root/global
if config check "$root/clone"; then
  echo 'Included wildcard unexpectedly passed check' >&2
  exit 1
fi
export GIT_CONFIG_GLOBAL=/dev/null

# Guard unrelated repositories before modifying their configuration.
git -C "$root/clone" remote set-url origin https://github.com/someone/else.git
before=$(git -C "$root/clone" config --local --get-all remote.origin.fetch)
if config apply "$root/clone"; then
  echo 'Unrelated origin unexpectedly accepted' >&2
  exit 1
fi
[[ $(git -C "$root/clone" config --local --get-all remote.origin.fetch) == "$before" ]]
