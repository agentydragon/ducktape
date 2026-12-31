# Cluster Decision Record

Standing decisions, invariants, and retirement records for the cluster — each
entry states the decision or constraint as it binds today. Open work lives in
<plan.md>.

## CNI: Cilium with VXLAN

VXLAN tunnel mode (UDP 8472). OVH and Proxmox nodes are not on the same L2; native
routing fails. The full network layering and MTU model (pod 1370 → Cilium VXLAN →
`nebula1` 1420 → `eno1` 1500, including the Cilium-`MTU`-is-underlay gotcha) lives in
<network.md>.

## Storage Strategy

Public-critical services run on distributed services (SeaweedFS, CNPG
Postgres) backed by OVH storage; storage-heavy services that tolerate home
downtime use Proxmox storage.

| Location | Services                                                 | Rationale                                          |
| -------- | -------------------------------------------------------- | -------------------------------------------------- |
| OVH      | Authentik, Grafana, Gateway, DNS automation, cert-mgr    | Always-on, critical path                           |
| Home     | Basalt inference                                         | Needs local GPUs, tolerates downtime               |
| OVH      | SeaweedFS, attic-db, GitLab, Nix cache, Loki/Mimir/Tempo | Storage and replication vary by service; see below |

CNPG uses individual clusters per app. Allowed placement, instance counts, and
Piraeus storage classes are maintained in <cnpg_conventions.md>.

## Control-plane scheduling

OVH Talos control-plane nodes carry the default
`node-role.kubernetes.io/control-plane:NoSchedule` taint. A workload may tolerate
that taint only as an explicit, owner-reviewed overflow exception in its GitOps
manifest. The exception uses `operator: Exists` with `effect: NoSchedule`; it does
not add a `NoExecute` toleration and does not remove the node taint.

The taint is the primary guard; the soft affinity below matters only for workloads
that explicitly tolerate control-plane scheduling.

An overflow exception must satisfy all of these rules:

- Keep the workload's OVH `region`/`zone` placement constraints explicit.
- Prefer non-control-plane nodes with soft node affinity on
  `node-role.kubernetes.io/control-plane` / `DoesNotExist`, so control planes are
  used only when ordinary worker placement cannot fit.
- Do not use `local-path-*`, `hostPath`, or `emptyDir` volumes. Those write to the
  node-local system disk and can still add noisy-neighbor I/O to etcd, even though
  all current OVH control-plane system disks are NVMe. Prefer stateless workloads or
  SeaweedFS-backed application PVCs instead.
- Record the workload-specific rationale next to the manifest's toleration and
  review any generated child pod template as part of the same change.

This is a scheduling fallback, not a general invitation to place application
workloads on control planes. The Authentik server/worker, Langfuse web/worker pods,
cli-proxy-api, Gatus, study-casino, and grocy-mcp-server are explicit exceptions
because their manifests use no local-path, hostPath, or emptyDir storage.

**Deviation: Authentik server/worker and Langfuse web/worker use control planes as
ordinary candidates.** Their stateless pods use external storage; allowing placement
on any eligible OVH node also relieves pressure on worker capacity.

**Deviation: cli-proxy-api skips the soft non-control-plane node-affinity
preference.** Its footprint (100m-1 CPU, 128Mi-512Mi memory, proxy-only network
I/O, no local storage) is light enough that control planes are meant to be
ordinary candidates for it, not last resort: it is a single-writer,
Recreate-strategy pod whose Codex OAuth refresh session cannot tolerate the
descheduler's `LowNodeUtilization` evictions (roughly every 15 minutes, driven
by the zone's two ordinary workers running hot), and a soft preference away from
control planes would keep steering the scheduler's replacement pod back onto
those same contended workers — recreating the churn this exception exists to
fix. It still keeps the hard taint toleration and the no-local-storage rule.

## OVH-Only Resilience Invariants

**Rule**: These services MUST work with OVH only (Proxmox completely down). No
Proxmox-pinned storage (`lvm-proxmox-*`, `local-path-proxmox`) or Proxmox-pinned
workloads.

| Service   | Status | Storage            | Notes                                                                                                             |
| --------- | ------ | ------------------ | ----------------------------------------------------------------------------------------------------------------- |
| DNS       | OK     | OVH CNPG (domain)  | Route 53 records reconciled by stateless ExternalDNS on OVH; Terraform retains domain registration and delegation |
| Website   | OK     | None (stateless)   |                                                                                                                   |
| Ingress   | OK     | None (hostNetwork) | Cilium Gateway on OVH                                                                                             |
| Authentik | OK     | OVH SSD tier       | CNPG `authentik-db-ovh` (OVH-HA); server + worker pinned to OVH                                                   |
| Grafana   | OK     | OVH SSD tier       | CNPG `grafana-db-ovh` (OVH-HA); grafana-operator managed, JWT auth, no admin creds dependency                     |

The DB manifests select `piraeus-ssd-local` for individual CNPG instances
(<cnpg_conventions.md> § R2).

**Compliance checklist** for critical-path changes:

1. No Proxmox-pinned PVCs (`lvm-proxmox-*`, `local-path-proxmox`) in dependency chain
2. No `topology.kubernetes.io/region: proxmox` affinity
3. Can schedule on OVH nodes
4. All upstream dependencies also pass 1-3

**Proxmox-dependent services** (tolerate downtime by design): Basalt inference,
ActivityWatch (central store on wyrm2, `piraeus-hdd-local`; device-side
importers buffer and re-push through downtime), the opt-in BuildBuddy KVM executor
on wyrm2. Not the Nix cache: attic runs pinned to
`hil-ovh`, `attic-db` is CNPG OVH-HA, and chunks live on a replicated OVH
Piraeus volume (<nix_cache.md>).

### Proxmox CSI removed (2026-07-16)

Proxmox CSI (`proxmox-csi-retain`) is gone. Two reasons: it hotplugs each PV as a
virtual SCSI disk onto the VM, capping PVs-per-node (`max-volume-attachments = 29`) —
too low, and OpenEBS LVM has no such limit; and only one k8s node runs on Proxmox any
more, so there is no reshuffling of PVCs between Proxmox nodes for a CSI to serve
(there was, when Proxmox hosted several nodes). It had also started crash-looping after
the network topology change broke its path to the Proxmox API, and with a single
physical Proxmox host LVM-local storage has the same failure domain anyway. Rationale
and full context: <lessons_learned/2026_07_16_disable_proxmox_csi.md>. Current
storage classes are defined in <../cdk8s/piraeus.py>.

The `lifecycle { ignore_changes = [disk] }` rule on the wyrm2 VM is back since
2026-08-05 (tombstoned in `terraform/main/proxmox-vms.tf`): two orphaned CSI-era disks
(scsi1/scsi2) remain attached to the VM, and letting tofu reconcile the incomplete disk
state would remap live disks. Deliberately detach them, then delete the rule so the
declared `disk` blocks become authoritative again.

## Public Exposure: hostNetwork Gateway, No LB/VIP

**Decision**: the public `cluster-gateway` runs Cilium Gateway API in
`gatewayAPI.hostNetwork.enabled` mode — Envoy binds 80/443 directly on the OVH
nodes, and Route 53 wildcard/apex records point at those node IPs. There is no
provider `LoadBalancer`/VIP. Setting `Gateway.spec.addresses` to static node
IPs is not a substitute for one: it would not add failover or change internet
routing.

(Historical: upstream
[cilium/cilium#42786](https://github.com/cilium/cilium/issues/42786) left
hostNetwork Gateways reporting `Programmed=False`/`AddressNotAssigned` while
traffic worked, so Gateway status was suppressed from alerting for months;
fixed by [cilium/cilium#46350](https://github.com/cilium/cilium/pull/46350),
picked up here with the 1.19.6 upgrade (#4912) — Gateway status is trustworthy
again.)

Revisit if we introduce a normal external exposure layer: with Route 53
pointing directly at node IPs, a downed node's share of packets is simply lost
until the record set is edited — the hostNetwork shape has no failover and
cannot provide it. More normal Cilium exposure models, if we decide to leave
hostNetwork mode:

1. Provider-managed load balancer: public OVH LB IP -> Kubernetes
   `LoadBalancer`/`NodePort` Service -> Cilium service handling -> Envoy ->
   backends. This is the ordinary "intermediate entity" model: the provider owns
   the routed public IP and health/failover behavior.
2. Provider-routed or floating VIPs: OVH Additional IP / routed address block ->
   Cilium `CiliumLoadBalancerIPPool` assigns Service IPs -> Cilium BGP or L2
   announcement advertises them. LB-IPAM only allocates IPs; it does not make
   arbitrary public addresses reachable unless the provider network routes them
   to us.
3. External LB to NodePort: a provider or self-hosted load balancer targets node
   ports, while Cilium still handles the in-cluster service path.

If we move to one of these, disable `gatewayAPI.hostNetwork.enabled` and let the
generated Gateway Service be the externally exposed object.

## Secrets: SOPS SSOT

SOPS holds Git-managed secrets (age-encrypted in Git, decrypted by Flux); some
credentials are generated or rotated in the cluster. ESO uses the Kubernetes provider,
mirroring secrets
cross-namespace — rotator-published tokens out of `flux-system`, shared agent
credentials out of `claude-sandbox`, Airlock OAuth tokens, CLIProxyAPI keys (stores in
`generated/external-secrets/config/`). Stakater Reloader restarts pods on changes. Vault was
decommissioned 2026-04-19: much higher bootstrap operational complexity, raft being
annoying on a 3-replica Vault, and its extra features not actually helping — SOPS + ESO
and friends are enough.

## cdk8s Adoption for Cluster Manifests

Some Flux Kustomizations' manifests are generated by Python cdk8s instead of
hand-written, into `cluster/generated` or `cluster/k8s`
(`cluster/cdk8s/manifest_roots.py`). Neither is committed on `devel`: CI
renders the tree and Flux deploys it from the `rendered` branch
(<../rendered/README.md>). Convert at Kustomization-directory granularity;
SOPS-encrypted secrets always stay hand-written.
Full design (the one-writer-per-byte-range principle, the `image-pins/` mechanism
for live Flux image automation, typed-vs-hand-rolled construct status): <cdk8s.md>.
Generator conventions: <../cdk8s/AGENTS.md>.

## Google OAuth Client redirect URIs (blocked upstream)

The Google Cloud OAuth client backing Authentik's "Sign in with Google"
source (client_id `230253529789-…`, referenced from
`tf/gitops/sso-providers/source_google.tf`) is hand-managed in the
GCP Console. In principle each forward-auth app has its own callback
URI (`https://<app>.allegedly.works/source/oauth/callback/google/`)
that would need appending to the client's Authorized redirect URIs by
hand, `redirect_uri_mismatch` being the failure mode. The behaviour
itself is intentional in Authentik
(<https://github.com/goauthentik/authentik/issues/19883> closed as
not-planned); standalone proxy outposts run flows on the proxied
domain. Domain-Level forward-auth would centralise the callback but
sacrifices per-app group restrictions
(<https://docs.goauthentik.io/add-secure-apps/providers/proxy/forward_auth/>),
which is the entire reason for using forward-auth here.

**Observed in practice**: the per-app URIs have not been registered,
yet auth-proxied services keep working, with only occasional strange
Authentik errors. **Hypothesis** for the gap: flows normally run on
`auth.allegedly.works` against an existing Authentik session, so the
proxied-domain Google callback is rarely exercised; a fresh Google
sign-in started on a proxied domain is the case expected to fail with
`redirect_uri_mismatch`, and the occasional odd errors may be this
surfacing.

**Why this isn't behind GitOps yet:** Web Application OAuth 2.0
Client IDs in GCP have no public CRUD API
(<https://issuetracker.google.com/issues/116182848>, filed 2018),
hence no Terraform resource
(<https://github.com/hashicorp/terraform-provider-google/issues/6074>).
`google_iap_client` is IAP-only; `google_iam_oauth_client` is
Workforce Identity Federation-only — neither covers the type of
client in use. Migrating to one of those products to unblock GitOps
is a much larger lift than the manual click.

Hit list when this changes:

- [ ] Watch <https://issuetracker.google.com/issues/116182848> for a
      public OAuth-client management API. When it lands and the
      Terraform provider gains a resource, move the client and its
      redirect URIs to TF.
- [ ] Until then: when a per-app callback URI is added by hand, record
      it in the app's commit message so future audits can rebuild the
      list from git.

## Kubeconfig Endpoints (Current State)

| Consumer                      | Endpoint                   | Mechanism                                        |
| ----------------------------- | -------------------------- | ------------------------------------------------ |
| Talos nodes (kubelet)         | `localhost:7445`           | KubePrism (built-in Talos API proxy)             |
| NixOS workers (wyrm2, rugged) | `localhost:7445`           | haproxy -> all CP Nebula IPs                     |
| TF state / `cluster/.envrc`   | `api.allegedly.works:6443` | `terraform/main/kubeconfig`, written by OpenTofu |
| `~/.kube/config` (wyrm2)      | `localhost:7445`           | Via local haproxy                                |

Claude Code web uses `kubeapi.allegedly.works:443`, which terminates publicly
trusted TLS and forwards bearer authentication to the API server. Direct admin
access uses `api.allegedly.works:6443` and preserves client-certificate authentication.

## OpenTofu State Backend

The former TF roots are consolidated into `cluster/terraform/main/` with a PG backend
(CNPG `tofu-state-db-ovh`, schema `main`, OVH SSD tier). The cluster has scheduled
barman-cloud backups and continuous WAL archiving with a 30-day retention policy.
They are stored in SeaweedFS in the same OVH failure domain; offsite backup remains
open in <plan.md>.

Crossplane's OpenTofu provider manages state for the migrated GitOps roots. Its
Workspaces and the remaining tofu-controller runners use the same PostgreSQL backend.
Reflector mirrors the credentials into `flux-system`. Each GitOps root keeps its
schema through a controller handoff or module rename. Infra-drift plans the bootstrap
root against its existing `main` schema.

Zero `terraform_remote_state` dependencies — everything is in the same root. Persistent-auth
resources have `lifecycle { prevent_destroy = true }`. Bootstrap uses targeted applies
(`-target`) instead of separate directories. Single `proxmox` provider using
`PROXMOX_VE_API_TOKEN` env var (`root@pam`).

**Access**: From k8s workers (wyrm2, rugged), `.envrc` auto-detects ClusterIP and connects
directly — no port-forward. From non-workers, fall back to `kubectl port-forward`.

## GitHub Webhook Reconciliation

Flux `Receiver` at `flux-webhook.allegedly.works`. GitHub webhook registered by
`flux-webhook-token` Terraform (`github_repository_webhook.flux_receiver`). The receiver
annotates the `flux-system` and `ducktape` sources on every push (any branch), so the
sources themselves poll every 30m, only as the net for a lost delivery.

## InvenTree API Token Provisioning

The parked [provisioner](../archive/inventree_token_provisioner/provision.py) writes
`inventree-api-token` in the `inventree` namespace. [ESO](../parked/inventree/token-provisioner/token-eso.yaml)
mirrors it into `claude-sandbox`. [Revival checklist](../parked/inventree/TODO.md)

## CPU limits policy (VPA)

For workloads with expensive cold starts (Python/JVM),
use `"controlledValues":"RequestsOnly"` so VPA only sets CPU requests and never
adds a CPU limit. CFS CPU limits are a hard rate limiter enforced by cgroups
regardless of node load — a pod capped at 60m gets 60ms/s of CPU even on a
completely idle node. Removing the CPU limit lets cold-start bursts use idle
capacity; when the node is contended, CFS shares CPU proportionally to requests
(compressible resource — no pod is killed). `controlledValues` applies to both CPU
and memory, so `RequestsOnly` also leaves memory limits at their declared values.

See the facade Deployment in `cluster/cdk8s/tana_mcp/app.py` for a working example
(fastmcp takes ~6 CPU-seconds to import; at 60m limit this costs 100s wall time).

## Dropped Services

- **Capacitor** (2026-03-22): Removed. `ghcr.io/gimlet-io/capacitor-next` requires a
  proprietary license key despite the Apache 2.0 source license — the license check is
  injected in Gimlet's private build pipeline, not in the published source. Weave GitOps
  (the main alternative with dep graph visualization) has had no stable release since
  2023-12-06. Use Headlamp + `flux` CLI instead.
- **ARC (GitHub Actions runner)**: decommissioned 2026-04-11; manifests deleted
  2026-08-05 (#3773).
- **Harbor**: parked 2026-06-02 (#1822); manifests archived under `x/harbor/` (#3967);
  deleted 2026-08-27 after #4856. Mostly a registry for props, which then used the Forgejo
  registry; the replacement track is the `oci-cache` lighter-registry item in <plan.md>.
- **Kagent** (2026-07-21): Retired after noisy MCP results repeatedly exceeded the z.ai
  prompt limit and killed sessions. Kagent had no client-side tool-output budget, and its
  between-turn compaction could not prevent a single turn from overflowing context. See
  <../archive/2026_07_kagent/README.md>.
- **OpenClaw gateway / OpenShell** (2026-07-31): manifests deleted rather than parked.
  The gateway was unused and wedged (no exec traffic, idle orphaned sandboxes), and the
  operator could not be egress-confined (`docs/personal_agents/findings/` F3).
  The independent [Public Coder deployment](../parked/public-coder-agent/README.md#paused)
  and [Haku spike](#haku-openclaw-spike-retirement) have since stopped.
  The former `openclaw-gateway` and `openclaw-sandbox` namespaces were retired after their
  retained credentials moved to `agents/shared-secrets`; see
  <../archive/2026_08_openclaw_namespace_retirement.md>.
  Evaluated alternatives: `docs/personal_agents/verdicts.md`.
- **LiteLLM ChatGPT sub-instance** (`litellm-chatgpt`, deleted 2026-08-06): a second
  LiteLLM Deployment holding its own ChatGPT/Codex OAuth session on a PVC, serving the
  `*-chatgpt` models over the Responses API; superseded by
  [CLIProxyAPI](../cdk8s/cli_proxy_api/README.md). [#3198] had already isolated it so an
  expired token could not crashloop the main proxy; what retired it was
  re-authentication: LiteLLM has no in-place login, so every new token meant an
  interactive `codex login`, reshaping into LiteLLM's flat `auth.json`, a SOPS commit,
  and an init-container guard to replace the PVC copy — a guard wrong twice ([#3199];
  2026-08-06, ~3h crashloop) because it could only test the file's shape, never whether
  the credential works. **Lesson**: a credential that rotates on use and can only be
  minted interactively does not belong in a checked-in secret. CLIProxyAPI logs in
  against the running pod (`-codex-device-login`), keeps the session alive with a
  refresh worker, and never puts the upstream OAuth session in git. The `*-chatgpt`
  model names survived the swap: LiteLLM served them over CLIProxyAPI's native
  `/v1/responses` (`openai/` passthrough, not a bridge), so the baked configs pinning
  those names (<../../x/codex_pod_image/home.nix>, `oai_lane_models`) needed no rebuild, and the `codex-*` entries
  stayed on `anthropic/` → `/v1/messages` for Claude Code. [#4823] later established
  the account/wire/model naming scheme and retired both
  legacy name families. The CLIProxyAPI subscription routes now use
  `chatgpt-sub/oai-responses/*` / `chatgpt-sub/ant-messages/*`.

  [#3198]: https://github.com/agentydragon/ducktape/pull/3198
  [#3199]: https://github.com/agentydragon/ducktape/pull/3199
  [#4823]: https://github.com/agentydragon/ducktape/issues/4823

## Parked application manifests

These applications stay in the tree for possible revival and usually are not actively
reconciled. Their Flux Kustomizations are either retained as suspended declarations with
the `ducktape.org/parked` annotation or removed from the active root bundle. A teardown
may keep a narrow cleanup Kustomization active for one reconciliation to prune its inventory.
Non-ducktape-owned manifests stay under `cluster/parked/<name>/`; ducktape-owned
manifests stay with their project under `deploy/` (see <../AGENTS.md> § "Parked
applications").

- **Tetragon** — parked in `cluster/parked/tetragon/` after repeated node labels
  accounted for 91.5% of a 50 MiB export sample on ovh-ns104952. Alloy strips
  them after local writes. The Helm release was uninstalled. The namespace,
  CRDs and Alloy consumers remain. Before resuming, choose a release with
  [source filtering](https://github.com/cilium/tetragon/pull/6232), exclude
  `node_labels` and verify raw exports. Restore the generated path and artifact
  generator entry and set `suspend=False` on the Flux Kustomization.
- **[OpenClaw (public-coder-agent)](../parked/public-coder-agent/README.md#resuming)**:
  fully unwired. No PVC remains. Recover from the retained Restic bucket.
- **Haku managed agent**: `haku/runtime/x/managed_agent/self_hosted/deploy/` — the
  self-hosted in-cluster worker (Runtime B), parked by operator request. Its Flux
  registration, artifact generation, and source checkout are removed; automatic image
  build/publish is removed and its NixOS system is omitted from Attic targets, while
  the flake output stays available for deliberate manual builds.
- **Agentplane repository index**: `cluster/cdk8s/agentplane_index/` — removed from the
  active bundle 2026-10-20 and its namespace and CNPG data deleted (disposable: it rebuilds
  from Git and Ollama). The cdk8s module and image build stay for revival; automatic image
  publication, Flux tracking, and the unused image pin were removed. See its README.
- **InvenTree**: decommissioned. [Revival checklist](../parked/inventree/TODO.md) for images, credentials, and Flux owners.
- **agent-box**: `cluster/parked/agent-box/` — inactive while the unschedulable
  legacy VM is retired; the VM and its local disk stay untouched until explicitly
  deleted.
- **gecko**: `cluster/parked/gecko/` — same legacy-VM retirement hold as agent-box.
- **sdr**: `cluster/parked/sdr/` — suspended pending the radio re-set-up
  post-relocation (not unblocked by atlas/wyrm2 returning). Keep the RTL-TCP image
  publishing job and Flux image tracking available for revival.
  [Owner decision on SDR](https://github.com/agentydragon/ducktape/pull/18583#issuecomment-7059852738).
- **codex-pod**: the
  [Codex image and deployment](../../x/codex_pod_image/deploy/README.md)
  lost Flux and publishing. Its [parked credentials](../parked/codex-pod/README.md)
  need replacement. Its Forgejo service user,
  SSH key, read grant on `ducktape` and token-mint Secret are no longer provisioned
  (formerly `tf/gitops/forgejo-agentydragon-repos`; restore from `d36a089448`), and neither is its
  rotated Forgejo tea token (`secrets/codex-pod-forgejo-tea-token.yaml`, last rotated
  2026-09-03). Its two LiteLLM virtual keys, `codex-pod` and
  `codex-pod-messages`, are also no longer provisioned.
- **budget (Fava)**: `cluster/parked/budget/` — decommissioned read-only Beancount
  ledger viewer. Its `budget` namespace remains active at
  `cluster/generated/budget-namespace/`. The ledger data lives in GitLab
  `agentydragon/ledger`. Its Authentik
  application and proxy provider were deleted through a `state: absent` blueprint, since
  removed, per <sso.md> § "Deleting Authentik providers or applications".
- **augur-evidence**: the evidence repository lives at GitLab `datasets/augur-evidence`;
  its Forgejo provisioning (`tf/gitops/augur-evidence`, `cluster/parked/augur-evidence/`) was
  deleted; restore it from git history.
  The market roster is kept at `finance/scraper/market-roster.yaml` for a future revival.
- **docker-ci**: `cluster/parked/docker-ci/` — decommissioned despite backing
  `x/loom/gym`'s on-demand forecasting-eval Job (`x/loom/gym/k8s/eval-job.yaml`); parked at
  operator request, accepting that an eval run needs reviving it first.
- **haku-dispatch**: the dispatch and worker-zone source and Flux owner were removed
  after a targeted read-only inspection found no Flux inventory, component namespaces,
  matching PVC/PVs, or named zone policies to clean up. The zone package had no active
  Flux owner. No cluster mutation was needed.

### Deleted manifests

Decommissioned, with nothing in the repository using them. Each was `cluster/parked/<name>/` at
`d37d07b64c`; restore one with `git checkout d37d07b64c -- cluster/parked/<name>`. Pins, storage
classes and Flux wiring are from the time it was parked.

| Name                                    | Needed to revive it, or still around                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| --------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `archivebox`                            | Its Kustomization was removed with `deletionPolicy: Orphan`, so check for its namespace and PVCs before assuming the captures are gone.                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `authelia`                              | Provider only: it can't sign users in through Google or GitHub, which Authentik does. `users.yml` is a placeholder; rotate the old credential in Git history first.                                                                                                                                                                                                                                                                                                                                                                                            |
| `browsertrix`                           | Also `cluster/charts/browsertrix`, the patched upstream chart. Tried as a private web archive and didn't work for us: deployed 2026-08-10 ([#3849](https://github.com/agentydragon/ducktape/pull/3849)), suspended a week later with its Helm upgrade stuck ([#4246](https://github.com/agentydragon/ducktape/pull/4246)). Git doesn't record any other reason. Its captures, volumes and bucket are deleted ([#7469](https://github.com/agentydragon/ducktape/pull/7469)). Replacement search: [#4363](https://github.com/agentydragon/ducktape/issues/4363). |
| `codex-nix-{pod,image-pod,pvc-uid-pod}` | Manual experiments with a Nix store in a Pod, never managed by Flux. A fresh volume mounted at `/nix` hides the image's own store.                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `egress-proxy-rugged`                   |                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `firecrawl`                             |                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `google-workspace-mcp`                  |                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `kubectl-machine-mcp`                   | Used by the parked [Anthropic-hosted Haku agent](../../haku/runtime/x/managed_agent/anthropic_hosted/README.md).                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `manifold-mcp`                          | Build wrapper `third_party/manifold_mcp_server/`: `f1f1ed6e1b`. Manifold deactivated the API key; create a new one.                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `openhands`                             | Upstream removed the Kubernetes runtime it relied on ([findings](../../docs/self_hosted_coding_agent_platforms.md#openhands)).                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `osm-mcp`                               | Build wrapper `third_party/osmmcp/` and its Go module entries: `ca1ec04d75`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `paperless`                             | Authentik provider, application and group: `8f5c464419` (`tf/gitops/sso-providers/provider_paperless.tf` and the `paperless` entry in `providers.tf`). [First-login gotchas](lessons_learned/2026_06_22_paperless_servicelinks_and_fresh_install_sso.md).                                                                                                                                                                                                                                                                                                      |
| `postscanmail-mcp`                      | Its [server](../../x/postscanmail_mcp_server/README.md) stays. The Authentik OAuth resources and image publishing are gone.                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `tandoor`                               | Replaced by Grocy.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |

**Wayback cache**: `x/loom/wayback/deploy/` — decommissioned by operator request, but this
is ducktape-owned code (`x/loom/wayback/cache/`), so its parked Flux declaration stays
colocated with its source rather than moving to `cluster/parked/`. Same for
**props**: `props/deploy/` — suspended 2026-08-20 for a temporary teardown, ducktape-owned
code, not part of this convention.

**Why `cluster/parked/`, not `archive/` or `x/`.** `archive/` (root README.md
§ Conventions) already means something else — curated historical-lesson docs, explicitly
"not a parking lot." `x/` (same section) is a maturity axis — "experimental, in-flux,
hasn't stabilized" — not a run-state axis; before this convention, `cluster/k8s/x/` held
only decommissioned apps with nothing actually experimental in it, and didn't cover the
flat-top-level cases (`egress-proxy-rugged/`, `inventree/`) at all. `parked` reuses the
vocabulary the `ducktape.org/parked` annotation already had.

### Haku OpenClaw spike retirement

The Haku OpenClaw compatibility spike is decommissioned, including its namespace, PVCs, manifests, image, dedicated Iron
proxy and Restic backup. Nothing of it can be restored. Haku sandbox, Haku CI, and public coder are not decommissioned.

The old app owner used `deletionPolicy: Orphan`; retirement first reconciled that
same Flux Kustomization against an empty manifest set to prune its inventory.
Live checks on 2026-10-02 at 20:03 UTC confirmed an empty inventory and deletion of
the namespace, PVCs, backup Flux owner, and dedicated proxy Deployment.

## Retire standalone agent workspaces and Claude compute (2026-10-02)

The standalone Codex namespace and Claude's shared mitmproxy were retired. Existing Flux
owners first reconciled empty directories to prune live resources. Live checks on
2026-10-02 at 21:57 UTC confirmed both owners Ready on the #8806 merge (`93ee322b`),
empty inventories, absent namespaces/Pods, and no workspace PVCs. The workspace
generator, parked manifests, image and `ws` client were later removed. Agentplane
replaced the pool; the upstream `agent-sandbox` controller stays because Agentplane uses it.

The unclaimed Codex warm workspace's PVC data loss was explicitly operator-approved;
these checks did not audit or securely erase backing storage. The mitmproxy, its
generator and its injection policy were deleted on 2026-10-13; admitting Claude Pods
again needs a new egress proxy.

Keep `claude-sandbox` as an identity/credential home for external sessions, with a
zero Pod quota and deny-all egress instead of an active compute lane. Shared agent
roles and credential delivery remain active. Disable only Claude's proxy injection
and retire its traffic-viewer SSO. Haku's proxy/CI/apps, public coder's workloads and
proxy, and the shared sandbox controller used by Agentplane remain unchanged.
Public coder's Iron-to-Agentplane migration is a separate change, recorded below.

## Remaining agent proxy migrations (2026-10-03)

The selected direction is **Agentplane egress**, not adopting Iron as a new Haku Console
adapter. [#5140](https://github.com/agentydragon/ducktape/issues/5140) owns the remaining
consumer inventory and retirement checklist.
[#5306](https://github.com/agentydragon/ducktape/issues/5306) retains the historical Iron
adapter investigation; carry forward relevant security/protocol requirements rather
than treating that proposal as the implementation plan.

- **Public-coder OpenClaw:** moved to Agentplane egress in #8850, then
  [parked](../parked/public-coder-agent/README.md).
- **Public-coder devbox:** retired on 2026-10-21 instead of migrating its Iron dependency.
  Its VM and disposable Bazel cache are removed; the OpenClaw state, diagnostics, and SSH audit
  recordings remain. The old public-coder Iron proxy and SSH route are no longer needed. This
  supersedes the migration question in [#8856](https://github.com/agentydragon/ducktape/issues/8856);
  Haku sandbox/CI egress stays separate and is not affected.
- **Other Haku sandbox/CI/egress consumers:** require fresh inventory and an explicit
  keep/migrate/consolidate/park decision under #5140. The public-coder migration does
  not authorize deleting them. Previously retired/parked workloads above stay retired;
  retain generators and the `claude-sandbox` identity/credential home.

Gateways may have upstream egress that sandboxed workloads must not have. Preserve
Cilium/network-policy confinement, per-workload identity, scoped credential substitution
and fail-closed behavior regardless of relay topology. Placement in staging egress
infrastructure does not grant staging application/operator access.

Remove Iron workloads and obsolete service, credential-mirror, trust, injection, RBAC
and network-policy wiring only after the last consumer **and rollback dependency** are
gone. Preserve shared/canonical credentials and obtain specific approval for any further
PVC/data loss. Verify live Flux pruning/resource removal instead of equating a manifest
change with decommissioning. Record changing task status in the linked issues rather
than duplicating their checklists here.
