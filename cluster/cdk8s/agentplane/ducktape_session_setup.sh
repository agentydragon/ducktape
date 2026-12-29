#!/bin/sh
# Setup runs once per Session, from its dedicated workspace. Leave an existing checkout
# and its uncommitted changes alone when a Session is resumed or an operator supplied one.
set -eu
if [ ! -d .git ]; then
  if [ -n "$(ls -A)" ]; then
    echo 'ducktape setup: nonempty directory is not a checkout; refusing to clone over it' >&2
    exit 1
  fi
  git clone --depth 1 --branch devel --single-branch https://github.com/agentydragon/ducktape.git .
fi
if [ "$(git rev-parse --show-toplevel)" != "$PWD" ]; then
  echo 'ducktape setup: expected a checkout rooted in the Session workspace' >&2
  exit 1
fi

# Keep the public upstream as the source of truth while making the dedicated bot fork the
# durable write and BuildBuddy source. A second remote without these settings makes `bbr`
# prompt for a remote in a non-interactive worker, and an inherited push remote can act as the
# wrong GitHub identity.
fork_url='https://github.com:443/agentydragon-agent/ducktape.git'
if git remote get-url agent-fork >/dev/null 2>&1; then
  git remote set-url agent-fork "$fork_url"
else
  git remote add agent-fork "$fork_url"
fi
git config --local remote.pushDefault agent-fork
git config --local buildbuddy.remote-bazel-remote-name agent-fork
git config --local buildbuddy.remote-bazel-default-branch devel

# The placeholder is substituted only when the request crosses the Agentplane egress proxy.
# It is local checkout configuration and must never be replaced with or printed as the real PAT.
git config --local --unset-all credential.helper 2>/dev/null || true
git config --local --add credential.helper '!f() { if test "$1" = get; then printf "%s\\n" username=agentydragon-agent password=agentplane-credential-github-pat; fi; }; f'

# Uses the repository's default_install_hook_types (pre-commit and prepare-commit-msg).
pre-commit install
