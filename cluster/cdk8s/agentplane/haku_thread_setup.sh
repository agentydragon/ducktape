#!/bin/sh
# The image ships no git identity and the Pod inherits none, so the first `git commit` fails with
# "Please tell me who you are" -- and for Haku that is the last step of a run, after the work. Set
# it before the clones, globally: the setup script and the harness share HOME (the runner forwards
# HOME), so one write covers commits made from either. Matches the identity haku-state's history is
# already written under.
git config --global user.name haku
git config --global user.email haku@allegedly.works
# Haku's GitLab account (haku-agent, tf/gitops/gitlab). The token is the placeholder the haku-gitlab
# egress policy substitutes. Setup runs in its own shell, so the variables go in a file to source.
install -d -m 700 "$HOME/.config/glab-cli" "$HOME/.config/haku"
cat >"$HOME/.config/glab-cli/config.yml" <<'EOF'
host: gitlab.allegedly.works
hosts:
  gitlab.allegedly.works:
    api_host: gitlab.allegedly.works
    api_protocol: https
    git_protocol: https
    token: agentplane-credential-haku-gitlab
    user: haku-agent
EOF
chmod 600 "$HOME/.config/glab-cli/config.yml"
printf 'export HAKU_GITLAB_USERNAME=haku-agent\nexport HAKU_GITLAB_TOKEN=agentplane-credential-haku-gitlab\n' >"$HOME/.config/haku/gitlab.env"
git clone --depth 1 --branch main --single-branch http://haku:agentplane-credential-forgejo-haku@forgejo-http.forgejo.svc.cluster.local:3000/haku/haku-state.git .
git clone --depth 1 --branch devel --single-branch https://github.com/agentydragon/ducktape.git ../ducktape
