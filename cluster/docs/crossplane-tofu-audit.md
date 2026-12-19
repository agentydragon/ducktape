# Crossplane and OpenTofu ownership inventory

Snapshot: 2026-12-18 (read-only `kubectl` plus `tf/gitops/`). Crossplane
reconciles GitOps OpenTofu roots through `provider-opentofu`. That is a
controller migration: those roots still use OpenTofu state, provider
credentials and provider APIs. Native Crossplane managed resources replace
OpenTofu for LiteLLM keys and teams. ExternalDNS owns the former Route 53 record
sets.

## Live controller inventory

| Owner                          | Live inventory                                                                                                                                                                                                                                        | Status at check                                                                    |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| Crossplane OpenTofu provider   | 10 cluster-scoped Workspaces: `agent-machine-access`, `alloy-otlp-bearer-token`, `cdviz-github-webhook`, `flux-webhook-token`, `gatus-sso`, `github-branch-protection`, `github-secrets-sync`, `gitlab`, `route53-domain-delegation`, `sso-providers` | 9 Ready and Synced; `gitlab` Ready but `Synced=False` (see below)                  |
| Crossplane LiteLLM provider    | 12 `Key` and 3 `Team` objects                                                                                                                                                                                                                         | First three keys Ready and Synced; the rest and the Teams not checked individually |
| Crossplane BuildBuddy provider | `provider-buildbuddy` installed; managed resources not enumerated                                                                                                                                                                                     | Provider Installed and Healthy                                                     |
| tofu-controller                | `home-switch`, `infra-drift`                                                                                                                                                                                                                          | `home-switch` "No drift"; `infra-drift` "Plan no changes"                          |
| ExternalDNS                    | Public Route 53 records                                                                                                                                                                                                                               | Ownership and adoption documented in [DNS automation](dns_automation.md)           |

`gitlab` reports `observe failed: ... secrets "haku-state-gitlab-registry-pull"
is forbidden` for `system:serviceaccount:crossplane-system:opentofu-gitlab`: the
Workspace's ServiceAccount lacks `get` on that Secret. Cause not investigated.

Ready conditions do not prove downstream consumer behavior.

## How ownership changed

- cdk8s renders inline Workspace modules from `tf/gitops/` roots. Flux applies
  them and Crossplane reconciles their OpenTofu state. See
  [Workspace source flow](crossplane-opentofu-artifact-triggers.md).
- The `gitlab` root now holds what earlier snapshots listed as separate
  Workspaces (`cpap-data`, `finance-agent`, `haku-state`, `thrive-scrape`; their
  names appear in `tf/gitops/gitlab/main.tf`). The Forgejo roots (`forgejo-*`,
  `haku-state`) were removed from `tf/gitops/` after their repositories moved to
  GitLab. A removed root's OpenTofu state or credentials may remain; verify the
  specific resources before cleanup.
- LiteLLM Keys and Teams are native Crossplane resources; the old `litellm-keys`
  root is gone. See [LiteLLM key definitions](../cdk8s/litellm/crossplane_keys.py).
- ExternalDNS manages the former Route 53 records. Domain registration remains
  in the `route53-domain-delegation` Workspace.
- The Kubernetes-secret roots for Ollama, the Gaffer GHCR pull Secret and
  LiteLLM master/salt Secrets were retired in #6049, #6053 and #6061 (all
  merged).

## Remaining work

Authentik Blueprints need a proven OAuth credential handoff; Secret migrations
need an explicit owner transfer and rotation plan. GitHub and GitLab objects
still have OpenTofu provider owners. A Workspace's Ready condition does not
permit deleting its state, controller permissions or credentials.

For migration sizing and candidate review, see
[PR #7421](https://github.com/agentydragon/ducktape/pull/7421) (open at check).
Recheck current state and consumer health at the time of any handoff. HCL block
counts from the 2026-11-23 snapshot (268 across 19 Workspaces) were dropped as
stale; `tf/gitops/gitlab/main.tf` alone has 52 `resource` blocks.
