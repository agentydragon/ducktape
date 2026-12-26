# Haku — Claude Code web "home"

Configuration for the Claude Code web environment that runs Haku. Haku lives
here (on Anthropic infra) and drives the cluster over `kubectl`; the
`haku-sandbox` namespace is its in-cluster compute surface.

## Environment settings (when creating the web environment)

- **Setup script:** paste the contents of [`env_setup.sh`](env_setup.sh) into the
  environment's setup-script dialog (see [Setup script](#setup-script)).
- **Environment variables:**
  - `DUCKTAPE_CLAUDE_HOOKS_PROFILE=haku/runtime/claude_web_env/profile.yaml`
  - `SOPS_AGE_KEY=<the haku age key>` — decrypt it from
    `secrets/haku-age-key.sops.yaml` (readable with your user ssh key) and paste it.
  - **The Claude Code native-telemetry block** from
    <../../../devinfra/claude/README.md> § Web Setup. The `otel forwarder` background
    command below only starts the localhost relay — nothing emits into it unless these
    are set on the environment too. `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=cumulative`
    is the load-bearing one: without it Claude Code emits delta-temporality metrics,
    which Alloy's Prometheus exporter drops silently, and Haku's traces reach Tempo
    while its metrics never reach Mimir. See
    <../../../cluster/docs/lessons_learned/2026_07_31_claude_code_otel_delta_temporality.md>.
- **Prompt:** `Execute haku/runtime/claude_web_env/run.md`
- **"Enable common package managers":** on.
- **Allowed domains:** the [default allowed domains](https://code.claude.com/docs/en/claude-code-on-the-web#default-allowed-domains)
  plus:
  - `*.anthropic.com`
  - `*.allegedly.works` — the cluster (kube API, GitLab, LiteLLM, haku-console, …)
  - `*.buildbuddy.io` — RBE/remote cache (only if Haku runs `bbr`)
  - `nixos.org`, `cache.nixos.org` — Nix channels + binary cache, so the
    `.#agent-haku` install (and any Nix/pre-commit work) pulls from the cache
    instead of failing (observed: `nixos.org` 403 without this).

## Setup script

[Claude Projects can start before checkout](env_setup.sh). Keep the
pasted script self-contained even if a single-repo session already has
the sources. Sync with [web setup](../../../devinfra/claude/web_setup.sh),
[Nix installer](../../../devinfra/install_nix_determinate.sh),
[cache keys](../../../nix/attic-pubkeys.json) and
[Bazel trust repair](../../../devinfra/claude/heal_ccr_bazel_trust.sh).
It installs `.#agent-haku` via shallow Git on `devel`
(`DUCKTAPE_FLAKE_REF` override) to avoid GitHub API rate limits.
The checkout’s [Setup hook](../../../devinfra/claude/web_setup_hook.sh)
reconciles the `bbr` remote.

## How a session boots

[Profile](profile.yaml) → [bootstrap](bootstrap.sh) → [run](run.md).
For managed sessions without a daemon see [foreground bootstrap](run.md#foreground-bootstrap).
[Session setup recovery](../../../devinfra/claude/claude_hook/docs/session_start_recovery.md)
covers missing tools, certificates and BuildBuddy.

- `K8S_*` selects `haku` in `haku-sandbox`. [Rotation](../../../cluster/cdk8s/authentik/jwt_roster.py)
  supplies `secrets/haku-k8s-jwt.yaml` for [kubeconfig](../../../devinfra/k8s/kubeconfig.py).
- `haku-gitlab` → `~/.netrc`, `glab` config and `~/.config/haku/gitlab.env`
  (`HAKU_GITLAB_USERNAME` and `HAKU_GITLAB_TOKEN`, sourced by the profile).
  `haku-mail-token` → optional `himalaya` config.
- Bootstrap repoints existing state checkouts to GitLab. Fresh clones
  appear at `~/haku-state` by atomic rename.
