# Crossplane provisioning migration

[#5943](https://github.com/agentydragon/ducktape/issues/5943) · [Inline Workspace design and identities](../docs/crossplane-opentofu-artifact-triggers.md)

## Remaining tofu-controller roots

Decide whether each can migrate without weakening its controls.

- [`home-switch`](../cdk8s/monitoring/home_switch.py) — require human approval of a
  specific plan, home-network placement and the switch CA mount.
- [`infra-drift`](../cdk8s/infra_drift/README.md) — preserve targeted, **plan-only**
  OVH checks, drift reporting and access to local modules, files and provisioners.
  The bootstrap root stays workstation-applied.

Audit shared backend and credential access. Per-root impersonation scopes Kubernetes
requests. The provider process still runs multiple roots.

Resolve or accept [#12157](https://github.com/agentydragon/ducktape/issues/12157)
([upstream](https://github.com/crossplane/crossplane-runtime/issues/791)).
On adoption, `Synced=True` can precede `Ready` and checksum by one drift poll
(~10 min). A missing `Ready` doesn't rule out an apply.

## Handoff and cleanup gates

1. Establish source packaging, runtime identity and grants. Stop the old writer
   before enabling the new one. Preserve the PostgreSQL schema, `default` workspace
   and resource addresses.
2. Check [Workspace policies and Flux health](../cdk8s/opentofu.py).
   `Orphan` with Observe/Create/Update protects infrastructure on Workspace
   deletion. An HCL change can still delete resources. Verify intended changes,
   `Ready=True` and current-generation `Synced=True` before retiring the old
   Terraform prune gate and source.
3. [Verify `Orphan` on the outer Flux Kustomization](../docs/cdk8s.md) before
   removing it. Recursive discovery can expose nested Workspaces to pruning.
   Check unchanged UIDs afterward.
4. Retire tofu-controller, runner, RBAC and sources only after the last live
   consumer leaves. Check [Flux references](https://github.com/agentydragon/ducktape/blob/rendered/cluster/k8s/flux/kustomizations.k8s.yaml)
   for shared Workspace artifacts (`authentik-tf`, `github-tf`) and the
   `litellm-keys-tf` credential before cleanup.

Rollback — pause Crossplane reconciliation, remove the Workspace with `Orphan`,
verify it released state, then restore the Terraform object. Never overlap writers.
