# public-coder-agent

A second OpenClaw agent at <https://public-coder-agent.allegedly.works>, separate
from the personal agent at `openclaw.allegedly.works`. Its job is opening pull
requests against **public** repositories as `agentydragon-agent`, which has its
own GitHub account and pushes to its own forks.

## Paused

Public Coder OpenClaw is paused while model-limit ownership is being simplified.
Nothing of the app runs in the cluster. The KubeVirt devbox, its disposable Bazel
cache, the devbox SSH route, the public-coder Iron proxy, and the Haku Kubernetes API
proxy are retired. No OpenClaw state, diagnostics or SSH audit-recording PVC remains
(checked 2026-12-18). The last state snapshot (2026-10-09) is a Restic
repository in the SeaweedFS bucket `public-coder-agent-backups`; the bucket, its IAM identity and
key are retained outside Kubernetes, and the Restic password is `backup/repository.sops.yaml`.

`public_coder/app.py` still renders the app, with its Namespace, into
`cluster/parked/public-coder-agent/app`, but no Flux Kustomization applies it;
`public_coder/backup.py` likewise renders the retired backup into `backup/`.

## Namespace and access removed

The `public-coder-agent` Namespace and everything that pointed at it are gone: the
`public-coder-agent-access` Kustomization with its `public-coder-agent-reader` and
`agent-public-coder-extended-diagnostics-reader` Roles, the namespace's common diagnostics
classification, Agentplane staging's binding delegation and external-workload admission for it,
and the gateway-side OpenClaw attachment: the `public-coder-openclaw` Identity, PolicySet and
PolicyBindings, the copied `public-coder-clickhouse`, `public-coder-matrix` and `brave-search`
egress credentials, and their CiliumNetworkPolicies. The LiteLLM key `public-coder-agent` now
reflects only into `haku-console`. The cluster-scoped `public-coder-agent-node-reader` and
`public-coder-agent-cluster-metadata-reader` ClusterRoles are not this app's: they serve the
Agentplane `public-inventory` PolicySet and live in `agent_rbac_base.py`.

Outside the namespace, the Authentik proxy route and SSO application for
`public-coder-agent.allegedly.works`, the `@public-coder-agent:allegedly.works` Matrix bot
provisioning, and the SeaweedFS tenant grant for the namespace are removed as well.

## Resuming

1. Add a Flux Kustomization for `app/` in `generate_manifests.py` (it renders the Namespace),
   and drop the parked annotation, per `cluster/AGENTS.md`.
2. Restore the gateway-side attachment from the commit that removed it (git history of
   `cluster/cdk8s/public_coder/egress.py`, `add_gateway_resources`): the standing Identity,
   PolicySet, PolicyBindings, credential copies and network policies, plus the Identity's
   Action PolicyBinding in `actions_staging_policies.py`. Add `public-coder-agent` to
   staging's `{external,standing}_workload_namespaces` and declare its standing registration,
   whose Secret holds the relay's SVID.
3. Add `public-coder-agent` back to the `public-coder-agent` LiteLLM key's reflection list
   (`litellm/crossplane_keys.py`).
4. Add `public-coder-agent` back to `seaweedfs/cluster.py` `TENANTS`, and restore the
   backup's `s3.PrivateBucket` (`adopt_existing=True`) from the git history of
   `public_coder/backup.py`; it adopts the retained bucket and its key.
5. Restore the OpenClaw replica count, restore state from the Restic repository, and wire
   the backup back up.
6. Restore the Authentik proxy route: the HTTPRoute in `authentik/proxy_routes.py` (600s
   timeout), and the `public-coder-agent-sso.yaml` blueprint (application and proxy provider)
   from git history, with its embedded-outpost entry.
7. Add a Matrix bot: a `Bot` in the provisioner's `BOTS`
   (`cluster/provisioners/matrix_user_provisioner/`) and its password Secret on the Job.
   `@public-coder-agent:allegedly.works` was deactivated and erased on 2026-12-18, and Synapse
   does not reuse deactivated user IDs, so pick a new localpart.

Before switching the app on, port the [archived workflow](ci/openclaw-image.yml)
to the [Nix image roster](../../docs/container-images.md#adding-a-new-container-image)
as `openclaw-image`. Use the GitLab repository in the [image pins](app/image-pins/kustomization.yaml)
and restore [pull-secret reflection](../../docs/container-images.md#gitlab-hosted-images)
for this namespace. The old workflow calls the removed `nix-image.yml`.

The [roster runner](../../../devinfra/ci/nix_images.py) runs `smoke` on the
host with the built archive at `result`. Port the workflow's Docker wrapper
so it extracts `openclaw.json5` from the [rendered config](app/app.k8s.yaml)
and mounts it alongside the [in-container script](ci/smoke-openclaw-image.sh).
Publish and pin the fresh image. Ensure it contains the gRPC-capable
`agentplane` CLI and verify `agentplane egress rules` through the sidecar.
Verify model budgets and credentials first. Memory search is disabled. The
previous route used Qwen3 Embedding 4B on Wyrm2. Before enabling search,
configure an available embedding service. Rebuild the durable index if the
embedding identity changes.

## Kubernetes API access removed

The Haku Kubernetes API proxy, its public route, ServiceAccount and cluster-admin
ceiling, Public Coder's kubeconfig and the Haku bearer substitution are gone;
resuming OpenClaw does not restore Kubernetes API access.

## Layers

| Directory | Contents                                                                                                             |
| --------- | -------------------------------------------------------------------------------------------------------------------- |
| `app/`    | Namespace, OpenClaw Deployment, config, state/diagnostics/retained-recordings PVCs, credentials, and NetworkPolicies |
| `backup/` | Retired VolSync backup definition and the Restic password                                                            |

The repository-owned tooling guide is <TOOLING.md>: which local, GitHub, AIQuota and ClickHouse
surfaces to prefer, and how Agentplane egress mediates them.

The agent also connects to Matrix as `@public-coder-agent:allegedly.works`.
Matrix is an official plugin baked into the derivative OpenClaw gateway's
trusted bundled-extension tree; loading it from an arbitrary config path would
deny the state-store capability it needs before sync. `openclaw plugins install`
cannot supply E2EE's native crypto either: npm runs with `--ignore-scripts`, so
the `@matrix-org/matrix-sdk-crypto-nodejs` that `@openclaw/matrix` ships never
downloads its binary (checked on 2026.9.5). The initial policy is
deliberately DM-only and allowlisted to
`@agentydragon:allegedly.works`; add explicit room policy/config before using
it in group rooms.

## Egress model

Two layers, and the split matters:

1. **The app's `public-coder-agent-egress` NetworkPolicy is the fence.** The OpenClaw Pod may
   reach DNS, the Agentplane staging gateway on its proxy port, and in-cluster LiteLLM. It has no
   direct Internet or ClickHouse route. The `HTTP_PROXY` variables point to the local relay; the
   relay alone mounts the workload SVID, which needs a standing `WorkloadCredential` rendered
   before the Deployment is scaled up (`cluster/cdk8s/public_coder/egress.py`).
2. **Agentplane's `public-coder-openclaw` policy is the egress allowlist** (removed; restore it per
   [Resuming](#resuming)). It scopes destinations and credential substitution for the
   public-coder ServiceAccount. Every widening is a reviewable diff in its authoring module.

The model path never leaves the cluster: LiteLLM is reached directly, bypassing
the egress relay, via `NO_PROXY`.

## Analytics reader

The Haku Console `public-coder-agent` account has a dedicated native
ClickHouse account, `public_coder_analytics`, for normalized and raw AIQuota
history. The agent receives `CLICKHOUSE_PUBLIC_CODER_USER` and
`CLICKHOUSE_PUBLIC_CODER_PASSWORD`, but the password is a non-secret Agentplane
placeholder. A request to the private ClusterIP HTTP endpoint through the
existing egress relay causes Agentplane to replace it in Basic authentication;
the agent never receives the actual password. The account is restricted to
`SELECT` on `aiquota.aiquota_windows` and `aiquota.raw_http_observations`, the
read-only ClickHouse profile/quota, and the Agentplane gateway is the only
public-coder-side Pod allowed to reach ClickHouse on 8123. `NO_PROXY`
deliberately names LiteLLM only, rather than all Service addresses, so ClickHouse
cannot bypass credential substitution.

The GitHub credential stays in the Agentplane egress credential namespace. The
agent sees only the configured placeholder; egress replaces it in the
authentication header and only on scoped GitHub hosts. Brave Search follows the
same mediation model: the real API key is held only by Agentplane egress and is swapped into
`X-Subscription-Token` only for `api.search.brave.com`. That key is not this
agent's: its canonical SOPS source is
`cluster/k8s/external-creds/brave-search-api-key.sops.yaml`, and an
ExternalSecret syncs it into the credential namespace. Workstations decrypt the
same source file directly through `ducktape.sopsEnv`.

The dedicated Public Coder Haku bearer and its egress substitution were removed with the
Kubernetes API proxy. GitHub continues to use the egress-mediated `agentydragon-agent` token;
see <TOOLING.md> for the operational playbook.

The Matrix bot password is generated and retained by the existing Matrix user
provisioner. It is stored in the Matrix namespace as a SOPS-managed Secret and
copied into Agentplane's isolated credential namespace. The OpenClaw container
sends a non-secret placeholder in its password login body; egress replaces it
only on Synapse's login endpoint. The
provisioner sets the password only when creating the account, so reconciliation
does not revoke the bot's cached access token. The Matrix channel names the
local Agentplane relay explicitly in `channels.matrix.proxy`; the plugin's
guarded fetch path uses that per-channel dispatcher rather than Node's generic
proxy environment handling.

## Deviations worth knowing

- **Plain `Deployment`, not `OpenClawInstance`.** The operator's generated
  NetworkPolicy always contains an egress rule for 443/TCP with no destination
  selector, and `spec.security.networkPolicy` exposes only additive fields
  (`additionalEgress`, `allowedEgressCIDRs`) with no way to disable it. Since
  Kubernetes NetworkPolicies are unions of allows, that rule cannot be
  subtracted, and an operator-managed instance cannot be egress-confined. The
  cost is losing `autoUpdate` and the CRD ergonomics.
- **Blueprint-managed SSO provider**, against the stated preference for
  Terraform in <../../docs/sso.md>. Every proxy provider is a blueprint and
  `embedded-outpost.yaml` owns outpost membership; a Terraform provider would
  split one object graph across two owners. Moves with the rest under issue #987.
- **Agentplane egress relay.** The OpenClaw Pod carries a short-lived projected
  token only in the relay container; its ServiceAccount has no automounted token
  and receives no Kubernetes RBAC from this path.
- **`gateway.bind: lan`**, unlike the loopback-bound lab rig, because the outpost
  reaches this pod over the cluster network. What makes that safe is
  the app's `public-coder-agent-ingress` NetworkPolicy, which admits only the outpost's pods —
  without it any pod could forge `x-authentik-username`.

## Known gaps

- **Matrix token auth.** TODO: replace the password-body substitution with a
  Matrix access token once the provisioner can mint and rotate one without
  revoking Haku Console's independent session. Egress only substitutes the
  password in the login request; the login response can contain a session token.
- The egress NetworkPolicy's DNS rule has no destination selector, so port 53
  reaches anywhere and DNS tunnelling is not prevented. Narrowing to kube-dns is
  the obvious tightening; it is left as a follow-up so the first deployment
  matches what was validated in the lab.
- With `sandbox.mode: "off"` there is no isolation _inside_ the boundary: the
  agent runs as the harness and can inspect its process environment. For
  GitHub, that environment contains only the egress placeholder; the real token
  remains in Agentplane's isolated credential namespace. That is the accepted cost of not using OpenShell — see
  <../../../docs/personal_agents/findings/openshell.md> F1 for why OpenShell was not
  used.
- **PVC capacity enforcement.** `local-path-ovh-hdd` does not enforce requested
  PVC sizes, so workspace growth can consume the worker disk beyond its claim.
  Before treating this as durable agent storage, evaluate extending the
  OpenEBS LVM provisioner to OVH workers and migrating this claim to a
  size-enforcing LVM-backed StorageClass (or another quota-enforcing design).
- **Runtime image closure.** Profile and reduce the OpenClaw image before its
  next substantial expansion. It includes the gateway, Matrix plugin, and
  formatter/pre-commit tooling. The dedicated KubeVirt build environment was
  retired; future manual acceptance work needs an explicitly chosen host and
  identity rather than an SSH route from this agent.
