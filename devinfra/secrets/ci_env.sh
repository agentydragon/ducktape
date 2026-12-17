#!/usr/bin/env bash
# CI release credential decrypted from SOPS.
# Usage: source devinfra/secrets/ci_env.sh
#
# Age recipients: ci (+ admin via the individual CI secret files)
#   secrets/ci/*.sops.yaml:             admin, ci
#
# Consumed by:
#   - .github/actions/setup-ci-secrets (GitHub Actions)
#
# GITHUB_TOKEN is NOT sourced from SOPS here. GHCR pushes and any other
# workflow-run-scoped GitHub API use `${{ secrets.GITHUB_TOKEN }}` (the
# workflow-scoped token GitHub Actions provisions per run) plumbed through
# `bb remote`'s `x-buildbuddy-platform.env-overrides`. See
# .github/workflows/push-images.yml for the wiring.

# shellcheck source=_common.sh
source "$(dirname "${BASH_SOURCE[0]}")/_common.sh"

# GitHub releases (agentydragon account, contents:write on ducktape)
try_export GH_RELEASE_PAT "$REPO_ROOT/secrets/ci/gh-release-pat.sops.yaml" '["token"]'

# Restore the caller's shell options (do not leak our `set -euo pipefail`; see _common.sh).
_secrets_restore_shell_opts
