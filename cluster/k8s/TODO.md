# Cluster K8s TODO

## GitLab Toolbox backup scratch space

- [ ] Move `toolbox-tmp` off the node HDD system disk or schedule backups on SSD-backed
      `emptyDir` storage. On 2026-12-19, the registry-inclusive archive saturated
      `ovh-ns102453` `sda` for hours and stalled container creation. Size the replacement
      from the archive without the registry (`--skip registry` in
      `cluster/cdk8s/gitlab/app.py`).

## LiteLLM Crossplane provider pin

- [ ] Replace the pinned `agentydragon/provider-litellm` commit and private package after
      an upstream release clears stale `organization_id` state and preserves planned
      sensitive `key_wo` through Create and Update. Verify root-scoped Keys through read and
      update cycles. Upstream work remains open: [provider-litellm PR #1](https://github.com/TheCodingSheikh/provider-litellm/pull/1).

## Study Casino database backups

- [ ] Rehearse restoring `study-casino/study-casino-db` from barman backups
      (`CnpgBackup` in `cluster/cdk8s/study_casino/app.py`) before relying on them.

## ClickHouse `public_coder_analytics` user

- [ ] Inspect what the ClickHouse account can access, then retire it and
      `clickhouse-public-coder-credentials`. Public Coder OpenClaw, the only known consumer,
      is retired. References are `PUBLIC_CODER_USER` in `cluster/cdk8s/clickhouse/client.py`,
      the users block in `cluster/cdk8s/clickhouse/installation.py`,
      `cluster/k8s/clickhouse/cluster/public-coder-credentials.sops.yaml`, and
      `cluster/cdk8s/clickhouse/test_public_coder_clickhouse_reader_contract.py`.

## Secret layout

- [ ] Group flat agent token files under `secrets/` by owner or rotator. Update `.sops.yaml`,
      home-manager modules, and rotator paths together; current rotators write paths such as
      `secrets/*-k8s-jwt.yaml`.

## Proxmox drift watch

`cluster/generated/infra-drift/` currently plans the OVH half of `cluster/terraform/main`.
The Proxmox provider uses a full-root `root@pam!tofu` token, so do not put it in the
`tf-runner` pod without narrowing credentials first.

- [ ] Determine whether `terraform@pve` can use a read-only role (`VM.Audit`,
      `Datastore.Audit`, `Sys.Audit`) to refresh the needed resources:
      `proxmox_virtual_environment_{vm,role,user,user_token}`. Its current
      `TerraformAdmin` role is broader.
- [ ] If refresh works with scoped credentials, add the two VMs and persistent role, user,
      and token to `infra-drift` targets, then provide `infra-drift-proxmox-token`. Include
      `proxmox_virtual_environment_vm.wyrm2`, whose PCI passthrough is applied by hand and
      whose TF definition says it keeps configuration in sync.
- [ ] Verify the provider works when `SSH_AUTH_SOCK` is absent. Pin `rebuild_image = false`
      in the CR vars; otherwise the wyrm2 VM dependency may add an SSH-to-Proxmox check and
      `nix build` to the graph.

## OpenTofu full plans

- [ ] Recheck the no-target `tofu plan` and restore a bounded full-plan path. Targeted Talos
      plans converged, but the full plan stalled during provider refresh even with the ignored
      `terraform/main/kubeconfig` regenerated for `https://api.allegedly.works:6443`. Identify
      the blocking provider before relying on global drift output as a rollout gate.

## VPA memory audit — are these limits really needed?

Goldilocks uses `controlledValues: RequestsOnly` after the 2026-08-09 LiteLLM outage, so
limits now come from manifests. The cdk8s Namespace helper defaults auto-mode namespaces to
that policy; hand-written parked namespaces declare it explicitly. A namespace with its own
policy opts out of the default and must set `controlledValues` for container policies
(`airlock`, `langfuse`).

The limits below were raised to clear observed VPA upper bounds and tagged
`TODO(vpa-memory-audit)` at their declarations. Treat the values as safety ceilings until
investigated; the observed use may be a leak rather than a working set.

- [ ] Investigate `haku-console` server (512Mi → 3Gi; VPA saw 1.29Gi).
- [ ] Investigate `grocy` mcp-base server (256Mi → 768Mi), `tana-mcp` firebase-resigner
      (128Mi → 256Mi), `tana-mcp-facade` server (256Mi → 512Mi), `props` (1Gi → 1.5Gi),
      and `activitywatch` readonly-proxy (64Mi → 128Mi).
- [ ] Add a `cluster/validation` check rejecting unknown `goldilocks.fairwinds.com/*`
      annotation keys. The invented `cpu-min` key was silently ignored in litellm (#3856)
      and langfuse; litellm's mistake surfaced during the outage.

## SecurityContext

Talos enforces baseline Pod Security Standards through PSA. Explicit Deployment
`securityContext` remains defense in depth; low urgency. Add it to grocy-sf, grocy-vallejo,
proxmox-proxy, tana-mcp, props, and atuin.

## SeaweedFS operator keeps `Bucket` placement rules after delete

Investigation and version-specific evidence: [Bucket placement cleanup](../debug/seaweedfs_bucket_placement_cleanup.md).

- [ ] Check upstream for an existing issue or PR and file one if absent. The 2026-12-25
      search found no matching issue or PR.
- [ ] After deleting a placement-pinned bucket, remove its stale filer rule with
      `fs.configure -locationPrefix=/buckets/<name>/ -delete -apply` in `weed shell`.
- [ ] Before making `placement` explicit on every `Bucket`, verify how a new path rule affects
      existing objects. This needs a placement field on the wrapper in
      `cluster/cdk8s/providers/seaweedfs/bucket.py`. Attic's SSD move is tracked in
      [#26402](https://github.com/agentydragon/ducktape/issues/26402); the throwaway bucket
      test confirmed only that new filer writes reached SSD volumes.

## SeaweedFS: per-bucket I/O on each volume server

The metric gap and proposed additive counters are documented in
[per-bucket I/O investigation](../debug/seaweedfs_per_bucket_io.md).

- [ ] Search upstream for an existing issue/PR and open an issue before proposing counters.
      Preserve existing label sets; measure handler overhead and test collection attribution
      for read, write, delete, EC volumes, and unknown volumes.
- [ ] After upstream implementation and rollout, verify new series on all six volume servers
      and add estimated per-node/bucket request and byte panels to `volume-io`. Label the
      split as a logical-counter estimate, since page cache, vacuum, and index writes skew
      physical I/O. Remove the interim limitation note only when replacement panels land.

## Attic: database pool timeouts

Counts, calm-period sample, and hypotheses are in
[Attic pool investigation](../debug/attic_db_pool_timeouts.md). The burst cause is not
confirmed.

- [ ] Capture `pg_stat_activity` during a CI-heavy window and line it up with timeout
      timestamps to find what holds the ten default connections.
- [ ] If timeouts remain disruptive, evaluate stateless `api-server` replicas with one
      garbage collector and migrations as a Job. Each replica adds ten connections; three
      would use 30 of PostgreSQL's 100. Migrations may be irreversible; inspect before
      upgrading. Keep the current rotator/bootstrap Job assumptions in the design review.

## Slim down `authentik-jwt-rotation` image

- [ ] Remove bundled shell tools such as `curl` and `git` if the standard Python image
      pattern with `pygit2` and CA certificates covers the job.

## Gateway: `allowedRoutes` Selector (belt-and-suspenders; deferred)

Admission policy and RBAC already prevent agent namespaces from writing routes and
Gateways. The gateway-layer selector remains deferred until Cilium [#42159](https://github.com/cilium/cilium/issues/42159)
is fixed and built-in `default` and `flux-system` route namespaces can receive selector
labels. Then switch listeners to `from: Selector` and remove the now-redundant denylist.

## Haku `haku-ui` / workloads pipe — hardening follow-ups

- [ ] Consider bounded Terraform `tfstate.lockTimeout` retries, then failure-test runner
      node loss. PostgreSQL keepalives detect dead runner sessions in about two minutes;
      RCA and recovery matrix:
      `cluster/docs/lessons_learned/2026_07_11_tofu_pg_orphaned_session_lock.md`.

## Ship atlas's host journal to Loki

The NixOS and Talos Kubernetes node logging paths are documented in
[Alloy](../cdk8s/monitoring/docs/alloy.md). The remaining gap is atlas, the off-cluster
Proxmox host; its journal needs a host-level shipper over Nebula because
`*.svc.cluster.local` does not resolve there. Broader GPU plan:
[GPU lockup followups](../../debug/atlas/gpu_lockup_20260718/followups.md).

- [ ] Ship atlas's host journal to Loki with a host-level Alloy service and a Nebula-reachable
      write endpoint. This is host configuration, not the k8s GitOps tree.

## GPU metrics (DCGM) — follow-ups

DCGM exporter is deployed on wyrm2, but configured field 230
(`DCGM_FI_DEV_XID_ERRORS`) is unsupported on these GeForce RTX 5090s and produces no series.
The guest journal → Loki remains the authoritative XID path. Track telemetry work in the
[GPU lockup followups](../../debug/atlas/gpu_lockup_20260718/followups.md).

- [ ] Keep the local CSV poller until DCGM telemetry covers a full fall-off cycle; it remains
      the only before archive. Test the experimental XID collector on GeForce before relying
      on it.
- [ ] Consider scraping per-GPU AER correctable counters if existing PCIe replay metrics are
      insufficient. AER counters exist on endpoints; AMD root ports do not expose counters.

## Alloy: syslog on the host network

- [ ] Fold `alloy-syslog` into optiplex's node-local `alloy-nixos` collector. Keep the
      listener exclusive to optiplex and bind it to the LAN address on host networking.

## Alloy `allow_arbitrary_file_access`: decide the residual components

ServiceMonitor file access limits, VolSync options, and control-plane monitoring state are
owned by [the Alloy operations note](../cdk8s/monitoring/docs/alloy.md).

- [ ] Restore controller-manager and scheduler metrics and alerts after
      [#8567](https://github.com/agentydragon/ducktape/issues/8567) selects a valid loopback
      scrape topology; remove temporary ServiceMonitor and alert disables in
      `cluster/cdk8s/monitoring/stack.py` and verify all control-plane nodes.
- [ ] Verify VolSync's post-rendered ServiceMonitor has no local-file credential fields and
      is scraped by Alloy. If the chart still emits `bearerTokenFile`, remove it in the
      post-render patch or use an upstream values knob; consider arbitrary file access only
      after reviewing the broader Alloy-container read scope.
- [ ] Re-evaluate the file-access setting if Alloy mounts any Secret.

## Jobs, CronJobs and init containers: when do they rerun?

Reloader ignores Jobs and CronJobs (`cluster/cdk8s/reloader.py`); audit which inputs must
rerun each one-shot task and which mechanism provides that behavior.

- [ ] Inventory every Job, CronJob, and init container with image, ConfigMap, Secret, and
      external-state inputs, required rerun triggers, idempotence, retry/deadline settings,
      history limits, and alert behavior.
- [ ] Remove `clickhouse-schema` manual name bumps. Image bumps on 2026-12-02 (#21374,
      #21740) changed the immutable Job template without changing `clickhouse-aiquota-schema-vN`,
      so Flux dry-run failed until `v13`. Evaluate dropping the versioned name and using
      `kustomize.toolkit.fluxcd.io/force: enabled`; verify the DDL remains safe to rerun and
      update the `schema.py` docstring.
- [ ] Choose the right trigger for each task: template/hash changes, explicit versioned name,
      TTL, CronJob schedule, pod start, or a controller. Versioned Jobs
      (`clickhouse-aiquota-schema-vN`, `setup-gpt-oss-vN`) rerun only after a manual name bump;
      the atuin and matrix provisioners rerun on TTL even without an input change. Template
      hashes cover image and hash-suffixed ConfigMap changes, not an unhashed Secret. Check
      Secret rotation and tasks split across a Job and CronJob (grocy user-perms
      provisioner/reconciler).

## `descheduler` namespace

`cluster/cdk8s/descheduler.py` still installs into `kube-system`; no reason is recorded.
Check `stateful_infra` and `piraeus_storage` for references before moving it. A HelmRelease
namespace move uninstalls then reinstalls the CronJob. Keep it in `kube-system` if nothing
needs the move, then remove this entry.
