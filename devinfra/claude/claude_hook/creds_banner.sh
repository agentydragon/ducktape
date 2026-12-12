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
## Forgejo (git.allegedly.works)
Read-only Forgejo service account `claude` for agent sessions; HTTP Basic credentials in k8s `claude-sandbox/claude-forgejo-credentials`. Fetch on demand — not exported to the env:
```
U=$(kubectl get secret -n claude-sandbox claude-forgejo-credentials -o jsonpath='{.data.username}' | base64 -d)
P=$(kubectl get secret -n claude-sandbox claude-forgejo-credentials -o jsonpath='{.data.password}' | base64 -d)
git clone "https://$U:$P@git.allegedly.works/<owner>/<repo>.git"
curl -su "$U:$P" https://git.allegedly.works/api/v1/user/repos   # list repos the account can read
```
`tea` config for the same account is also published as k8s `claude-sandbox/claude-forgejo-tea` by forgejo-token-rotation. To use it in a session that has `tea`, write its config field to tea's config path:
```
mkdir -p ~/.config/tea
kubectl get secret -n claude-sandbox claude-forgejo-tea -o jsonpath='{.data.config\.yml}' | base64 -d > ~/.config/tea/config.yml
chmod 600 ~/.config/tea/config.yml
tea whoami
```
In-cluster URL: `http://forgejo-http.forgejo:3000`. The account can read `cpap-data/cpap-data` (nightly CPAP EDF archive) and `budget-ledger/ledger` (generated budget Beancount ledger).

## GitLab (gitlab.allegedly.works)
For weekly Thrive Market scrapes, use `datasets/thrive-scrape`. The read-only Secret `claude-sandbox/thrive-scrape-gitlab-claude` provides `repo_url`, `username` and `password` for Git over HTTPS. Fetch on demand and keep credentials out of logs and remote URLs.
Haku's state repository is `haku/haku-state`; read it with `claude-sandbox/haku-state-gitlab-claude` the same way.
EOF
