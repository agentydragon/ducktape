#!/usr/bin/env bash
# Deletes every `rendered-pr/<number>` branch whose pull request is closed. Needs GH_TOKEN
# with contents write and GITHUB_REPOSITORY.
set -euo pipefail

gh api --paginate "repos/$GITHUB_REPOSITORY/git/matching-refs/heads/rendered-pr" --jq '.[].ref' \
  | while read -r ref; do
    number=${ref#refs/heads/rendered-pr/}
    if [[ $(gh api "repos/$GITHUB_REPOSITORY/pulls/$number" --jq .state) == closed ]]; then
      gh api -X DELETE "repos/$GITHUB_REPOSITORY/git/$ref"
      echo "Deleted $ref"
    fi
  done
