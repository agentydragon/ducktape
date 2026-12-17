#!/usr/bin/env bash
# Print a session-context banner about read-only Git credentials available
# in-cluster. Does NOT export anything — the agent fetches
# the secrets via kubectl when needed. Invoked as an after_env background
# command from both CLI and web profiles so the banner content lives in one
# place.
#
# Gate: only prints when SOPS env is available (proxied via
# $BUILDBUDDY_API_KEY, which is set by *_env.sh on successful SOPS decrypt).
# If SOPS isn't set up, kubectl against the cluster also won't work for the
# agent, so the banner would be useless noise.
#
set -uo pipefail

[ -n "${BUILDBUDDY_API_KEY:-}" ] || exit 0

cat <<'EOF'
## GitLab (gitlab.allegedly.works)
For weekly Thrive Market scrapes, use `datasets/thrive-scrape`. The read-only Secret `claude-sandbox/thrive-scrape-gitlab-claude` provides `repo_url`, `username` and `password` for Git over HTTPS. Fetch on demand and keep credentials out of logs and remote URLs.
Haku's state repository is `haku/haku-state`; read it with `claude-sandbox/haku-state-gitlab-claude` the same way.
EOF
