#!/bin/bash
# Sole kubeconfig writer for this profile. See README.md for inputs and run.md for recovery.
set -euo pipefail

# Managed sessions can lack the daemon and all profile exports (haku-state
# haku-bootstrap-claude-project-dir-unbound-2026, haku-session-start-hook-absent-managed-run-2026-07).
: "${CLAUDE_PROJECT_DIR:=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)}"
: "${K8S_JWT_SOPS_PATH:=secrets/haku-k8s-jwt.yaml}"
: "${K8S_USER:=haku}"
: "${K8S_NAMESPACE:=haku-sandbox}"
export CLAUDE_PROJECT_DIR K8S_JWT_SOPS_PATH K8S_USER K8S_NAMESPACE

state_dir="$HOME/haku-state"
state_url=https://gitlab.allegedly.works/haku/haku-state.git
ns=haku-sandbox

python3 "$CLAUDE_PROJECT_DIR/devinfra/k8s/kubeconfig.py" --write ~/.kube/config

gu=$(kubectl -n "$ns" get secret haku-gitlab -o jsonpath='{.data.username}' | base64 -d)
gp=$(kubectl -n "$ns" get secret haku-gitlab -o jsonpath='{.data.token}' | base64 -d)

umask 077
printf 'machine gitlab.allegedly.works login %s password %s\n' "$gu" "$gp" >~/.netrc

# Haku's GitLab account: glab's config, and the variables haku-state scripts read. profile.yaml's
# env_exports source the file, so commands after this script finishes see them.
install -d -m700 "$HOME/.config/glab-cli" "$HOME/.config/haku"
kubectl -n "$ns" get secret haku-gitlab -o jsonpath='{.data.config\.yml}' | base64 -d >"$HOME/.config/glab-cli/config.yml"
printf 'export HAKU_GITLAB_USERNAME=%q\nexport HAKU_GITLAB_TOKEN=%q\n' "$gu" "$gp" >"$HOME/.config/haku/gitlab.env"

# Canonical himalaya config recipe (haku-state's sources/mailbox.md points here),
# for himalaya 2.x. The token is embedded as a `raw` secret and re-materialized
# per session as the JWT rotates.
if mail_tok=$(kubectl -n "$ns" get secret haku-mail-token -o jsonpath='{.data.jwt}' 2>/dev/null | base64 -d) && [ -n "$mail_tok" ]; then
  install -d -m700 "$HOME/.config/himalaya"
  cat >"$HOME/.config/himalaya/config.toml" <<EOF
[accounts.haku]
default = true
email = "haku@allegedly.works"
imap.server = "imap://haku-mailbox.haku-mailbox.svc.cluster.local:1143"
imap.starttls = false
imap.sasl.oauthbearer.username = "haku@allegedly.works"
imap.sasl.oauthbearer.token.raw = "$mail_tok"
EOF
  chmod 600 "$HOME/.config/himalaya/config.toml"
else
  echo "haku warning: haku-mail-token secret is absent/empty; himalaya not configured"
fi

if [ -d "$state_dir/.git" ]; then
  # A checkout from before the GitLab cutover still points at Forgejo.
  git -C "$state_dir" remote set-url origin "$state_url"
  git -C "$state_dir" pull --ff-only || true
else
  # A partial clone once looked like empty state and caused duplicate items.
  echo "haku-state: cloning in the background (pid $$). Wait for bootstrap success before reading ~/haku-state."
  tmp_dir="$HOME/haku-state.cloning"
  rm -rf "$tmp_dir"
  git clone "$state_url" "$tmp_dir"
  mv "$tmp_dir" "$state_dir"
fi
git -C "$state_dir" config user.name haku
git -C "$state_dir" config user.email haku@allegedly.works
echo "haku ready: ~/.kube/config materialized, haku-state at $state_dir, ~/.netrc set"
