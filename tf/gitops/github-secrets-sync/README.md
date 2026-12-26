# GitHub Actions sync

[OpenTofu](main.tf) owns Actions secrets for `agentydragon/{ducktape,gaffer-private}`,
Ducktape’s `fork-ci-review` environment and `PROPS_REGISTRY_URL`. See the
[Workspace](../../../cluster/cdk8s/github_secrets_sync/workspace.py) for read grants.

## Shared fine-grained PAT

Scope to those two repositories. ESO copies
[`external-creds/github-agentydragon-2`](../../../cluster/cdk8s/external_creds.py)
from `cluster/k8s/external-creds/github-agentydragon-2.sops.yaml` to
[`flux-system/github-secrets-sync-pat`](../../../cluster/cdk8s/github_secrets_sync/secrets.py),
the Authentik and Attic rotators in `agents-infra` and `nix-cache`, and the
[rate-limit exporters](../../../cluster/cdk8s/github_exporter/app.py) in `monitoring`.

| Read/write permission | Consumer                                                                           |
| --------------------- | ---------------------------------------------------------------------------------- |
| Contents              | Rotators commit SOPS updates to Ducktape `devel`                                   |
| Secrets               | Both repositories’ Actions secrets, including GitLab image credentials             |
| Environments          | `fork-ci-review` approval gate                                                     |
| Variables             | `PROPS_REGISTRY_URL`                                                               |
| Administration        | [Branch ruleset](../github-branch-protection/README.md)                            |
| Webhooks              | [Flux](../flux-webhook-token/main.tf) and [CDviz](../cdviz-github-webhook/main.tf) |

Metadata read is implicit. Split credentials by responsibility before reducing
shared grants. On 403, inspect `X-Accepted-GitHub-Permissions` for the failing
endpoint. For `GET /repos/agentydragon/ducktape/actions/variables/PROPS_REGISTRY_URL`
look for `actions_variables`. Keep the variable’s import block until state
`github_secrets_sync` contains `ducktape:PROPS_REGISTRY_URL`.

## Credential handoff

- [`mint-automation-token`](../../../.github/actions/mint-automation-token/action.yml)
  takes `DUCKTAPE_AUTOMATION_PRIVATE_KEY` from Actions. Its source is
  `flux-system/ducktape-automation-github-app.githubAppPrivateKey`.
  [Release](../../../.github/workflows/release.yml) still uses `SOPS_AGE_KEY`.
- [Attic](../../../cluster/cdk8s/nix_cache/attic.py) publishes CI tokens directly
  to `nix-cache/attic-{ducktape-ci-reader,ducktape-ci-writer,gaffer-ci-writer}`.
  Flux owns Secret identities. The rotator owns data, checks tokens and annotates
  the Workspace with Secret identities and versions only. Reconciliation reads
  the Secrets and updates Actions. Periodic sync recovers missed notifications.
- Ducktape substitution uses `ATTIC_READ_TOKEN` (pull `main` and `gaffer`).
  Uploads use each repository’s own `ATTIC_TOKEN`. Neither writer has a SOPS mirror.
