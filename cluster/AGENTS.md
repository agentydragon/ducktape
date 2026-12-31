@README.md

Talos docs: start from `https://docs.siderolabs.com/llms.txt` (WebFetch).

## Invariants

Getting these wrong is destructive or silently corrupting.

- **Persistent auth survives bootstrap.** "Bootstrap/tear down/recreate the cluster" means
  `bazel run //cluster:bootstrap`. Persistent-auth resources (keypairs, CSI tokens, signing
  keys) carry `prevent_destroy`. Never remove a `prevent_destroy` rule unless the user says
  "including persistent auth" or "from scratch".
- **Merge and wait for the render before reconciling Flux** — it reads the `rendered`
  branch, which CI publishes about three minutes after a `devel` push
  (<rendered/README.md>). Reconciling earlier applies the old state and looks like a
  failed change.
- **A backing database restore can invalidate IDs in OpenTofu state.** Preserve the
  state and identify the reconciler before repairing affected bindings. Authentik and
  Forgejo examples are in [Resource ID Desync After Wiping a Backing Datastore](docs/troubleshooting.md#resource-id-desync-after-wiping-a-backing-datastore).
- **DNS and website must survive OVH-only** (README § "OVH-Only Resilience Invariants").

## Bootstrap

- Done = `bazel run //cluster:bootstrap` from committed state, plus the
  [Flux install](docs/bootstrap_dependencies.md#l5-flux-gitops) on an empty cluster → working cluster. Debug
  freely, but every fix lands as committed config, never an imperative patch. SSO is
  required for all in-scope apps.
- Bootstrap is the only supported method: preflight, targeted applies against
  `terraform/main/` (persistent-auth → infrastructure → full), SOPS age key deployment. Run
  with `dangerouslyDisableSandbox: true`, `timeout: 600000`; takes ~15–20 min.
- New Terraform modules get BUILD targets for format, lint, validate.
- Changing bootstrap prerequisites or recovery of its infra/access material: update
  <docs/bootstrap_dependencies.md> (app credentials, TF runners, service deps are
  documented with their owning component).

## Access

- SSH `root@atlas` (key auth); from wyrm2 before Nebula DNS is up, `root@10.2.0.2`.
- Run `talosctl` from `cluster/` (direnv supplies tools + config).
- Proxmox API is reachable only from the VLAN: pods need
  `nodeSelector: topology.kubernetes.io/region: proxmox`.

## Key files (`terraform/main/`)

`ovh-nodes.tf` (OVH bare metal), `home-nodes.tf` (home Talos workers), `proxmox-nodes.tf`
(Talos VMs on Proxmox: none running, kept for posterity/revival), `talos-machine-secrets.tf` (persistent), `cilium.tf`, `infrastructure.tf`
(Talos bootstrap, registry mirrors), `persistent-auth.tf` (`prevent_destroy`),
`nebula.tf` (per-node config + endpoint drift check).

## Secrets

Procedures: <docs/secrets.md>. SSO: <docs/sso.md>.

**SOPS files here set no `mac_only_encrypted`**, so the MAC covers metadata: a raw text
edit (e.g. adding an annotation) fails with `MAC mismatch`. Edit via `sops <file>` with the
cluster age key; without it, re-author the whole Secret as plaintext and `sops -e -i`,
minting fresh values for fields you can't recover (i.e. rotate).

## Manifest conventions

- Add `metadata.annotations.description` where name + namespace doesn't make the purpose
  obvious.
- In-cluster VMs should forward guest logs to a destination the cluster already collects;
  see <docs/troubleshooting.md> § Loki for the KubeVirt path and query.
- List configuration YAML in its consuming `configMapGenerator` and keep the `.yaml`
  extension. `//cluster/validation:test_kubeconform` schema-validates every YAML document with
  `apiVersion` and `kind`; application YAML without them needs no exclusion.
- A `HelmRepository`/`GitRepository` consumed by exactly one `HelmRelease` in the same
  component directory: put it first in `helmrelease.yaml` and list only that file in
  `kustomization.yaml`. Keep separate if reused, independently owned, or a consumer needs
  a single-document file.
- Classify common agent diagnostics in <cdk8s/namespace_access.py>. Put service-specific grants
  with the owning service. See [agent RBAC architecture](docs/agent_rbac.md#architecture).
- Pods failing to talk to each other (memberlist won't form, gRPC timeouts, intra-app probes
  failing): check CiliumNetworkPolicies first; they may need widening.
- CiliumNetworkPolicy for Gateway API backends, and for egress through a Cilium Gateway (needs
  the selected backend's identity and `targetPort`): <docs/cilium_network_policy.md>.
  Postmortems: <docs/lessons_learned/>.
- Python images have no system CA bundle: a workload making system-trust HTTPS calls (OIDC
  login, FastMCP auth, git) mounts `public-web-pki`. See
  <cdk8s/AGENTS.md#outbound-tls-from-a-workload>.

## Container Images

Guide: <docs/container-images.md>.

- **No YAML flow mappings (`{a: 1}`) in a manifest
  carrying an `$imagepolicy` marker** — `ImageUpdateAutomation` re-serializes the document
  when it commits a pin to the `rendered` branch. The rendered-branch publisher then takes
  the commit for a hand edit and stops publishing (<rendered/README.md> § Image pins). Use
  block style.
- For hand-written manifests, keep an `ImageRepository` and its single-use `ImagePolicy`
  in one `<name>-image.yaml`, repository first. Give `ImageUpdateAutomation` its own file.
  A Receiver reference alone does not require splitting the pair.

## Storage Selection

**One replication layer per data copy.** When a workload replicates the same data at the
application layer, use single-copy storage for each application replica and place those
replicas in distinct failure domains. Do not also replicate each replica's volume through
DRBD, SeaweedFS, or another storage layer. Check the StorageClass's actual replica count and
placement, not just its name. A single-instance workload may use replicated storage because
it has no application replica. CNPG details and an incident example: <docs/cnpg_conventions.md> § R3.

**SeaweedFS CSI is uninstalled.** Its manifests are parked in `parked/seaweedfs-csi/`; do
not bring it back for application PVCs. Prefer a Piraeus class suited to the workload's
durability and placement needs (<docs/piraeus.md>), following the one-replication-layer
rule above. SeaweedFS object storage used through S3 is unaffected. Use `local-path-*` only for:

- self-replicating stores needing a raw local disk — CNPG Postgres
  (<docs/cnpg_conventions.md>; never a DB on SeaweedFS);
- workloads with a documented need for node-local storage.

Before operating on SeaweedFS `Bucket`/`S3Identity`/`S3Credentials` objects, read
<skills/seaweed_operator/SKILL.md>.
For retirement, follow <docs/runbooks/seaweedfs_s3_retirement.md>; delete the
identity only after credential and other IAM writers have finalized.
For volume bytes above what the filer accounts for, follow <docs/runbooks/seaweedfs_orphan_chunks.md>.

### DRBD disk recovery

After a backing-disk I/O failure, do not bulk-clear `DrbdOptions/SkipDisk` and assume
reattachment healed the volumes. Inventory each resource's consumer, role, disk states,
and authoritative copy first. For a replicated resource with an active consumer, quiesce
the consumer and confirm the volume is no longer in use before reattaching its disk; then
recover one resource at a time, verify resync reaches `UpToDate` with zero out-of-sync
data, and check the application before proceeding. Preserve the sole healthy copy; do not
force promotion or discard data to make a sync proceed. Capture DRBD state before and after
attachment, and investigate a stalled sync rather than waiting indefinitely. This is a
precaution based on a suspected, not proven, diskless-primary reattachment issue:
<debug/2026_11_20_ovh_nvme_drbd.md>.

## Flux Kustomizations

- All Flux `Kustomization`s are generated into `k8s/flux/kustomizations.k8s.yaml`, applied by
  the bootstrap `flux-system` Kustomization (`cdk8s/flux_bootstrap/gotk-sync.yaml`). Validation tests read the rendered tree
  (`//cluster/rendered:tree`), not the checkout. A directory's `kustomization.yaml` lists only what Flux applies at `spec.path`, never
  its own Flux Kustomization.
- **Custom resources must transitively depend on the Kustomization installing their
  CRDs/operator**; an operator HelmRelease and its instances go in separate Kustomizations.
  Enforced by `validate_operator_dependencies` in
  `//cluster/validation:test_cluster_integration` (regression: `:test_crd_layering`).
- Before merging manifests that first use a new CRD field, verify the **installed CRD**
  in the target cluster supports it. Flux `dependsOn` can be satisfied by the previous
  healthy operator. For Agentplane PolicySets, run the
  [schema check](providers/agentplane/README.md#check-policyset-schema-compatibility-before-switching-writers)
  against the proposed manifests after the provider rolls out.

### Migrating stateful Flux Kustomizations

- Never rename/remove a Kustomization owning a CNPG Cluster, PVC, Bucket, or other persistent
  resource in the same unrehearsed reconciliation that adds its replacement (`prune: true`
  deletes the old inventory). First suspend the old owner and patch it live to
  `spec.prune: false`, `spec.deletionPolicy: Orphan`; verify, reconcile the replacement,
  confirm identical resource/PVC identities, then clean up. `suspend` alone is not safe.
- **Operators may copy `kustomize.toolkit.fluxcd.io/*` labels into Service selectors**, so
  an ownership change can drop endpoints before Pods roll (seen: Opstree Redis operator,
  Langfuse Valkey). Inspect generated Services' selectors and Pod labels first; if they
  participate, hand off an explicit label-transition procedure. Verify ready EndpointSlice
  backends and a connection from the consumer — identical manifests and Flux readiness
  don't prove continuity. See
  [the incident](docs/lessons_learned/2026_09_20_redis_operator_flux_labels.md).

### Parked applications

- A decommissioned or indefinitely suspended app whose source ducktape does **not** own
  (third-party image/chart/tool) moves whole to `cluster/parked/<name>/`, layout unchanged.
  Its Flux Kustomization stays in the central chart with `spec.suspend: true`.
  `flux_kustomization` sets `ducktape.org/parked: "true"` from the artifact's directory.
- Ducktape-owned code (`<project>/deploy/`, e.g. `props/deploy/`) keeps its manifests beside
  its source, active or suspended.
- `cluster/parked` is outside the manifest roots: the `cluster/validation` checks that walk
  those roots skip it, and image automation doesn't update its `$imagepolicy` pins. Its
  hand-written files are not published to the `rendered` branch, so `test_kubeconform`
  schema-validates only its generated ones. `props/deploy` is not published either.
- Full unwire only when explicitly asked: remove its Kustomization from the central chart,
  keep the manifests. If the operator drops the app for good, delete the manifests and record the
  last commit that had them, and why it went, in <docs/decisions.md> § "Deleted manifests".
  Revive a parked app by re-adding it without the annotation/suspension and moving
  the directory under a manifest root (`cdk8s/manifest_roots.py`).
- Inventory and reasons: <docs/decisions.md> § "Parked application manifests".

## Generated manifests

Generator output is not committed: everything under `cluster/generated` and `cluster/k8s`, every
`*.k8s.yaml` under `cluster/parked`, and the generated `kustomization.yaml` that `.gitignore`
lists. Hand-written inputs (SOPS secrets, configuration) sit beside their generator in
`cluster/cdk8s`. Change the generator and open the PR; CI renders the tree, comments the
manifest diff, and publishes `devel`'s render to the `rendered` branch Flux deploys
(<rendered/README.md>). To read a manifest locally, run
`bb run //cluster/cdk8s:generate_manifests`; Git ignores what it writes. New directories
go under `cluster/generated`; `cluster/k8s` is only for existing paths and `image-pins`. Layout rules above bind
generated directories only where the generator has a knob. Invariants over generated
objects are fleet rules or tests beside the generator, never new `cluster/validation/` tests
(that package keeps whole-graph checks over the rendered tree and hand-written-directory
tests). Conventions: <cdk8s/AGENTS.md>; design and what stays hand-written: <docs/cdk8s.md>.
