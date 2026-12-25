# Cluster Roadmap

Standing decisions and invariants: <decisions.md>.

## TODO: external dead-man's switch for the paging path

- [ ] Send the continuous `Watchdog` signal (currently routed to `null`) to an
      external service such as healthchecks.io or Better Stack, and alert on missed
      heartbeats. In-cluster alerts cannot report a broken delivery path: on
      2026-08-05 ntfy rejected delivery for 23 hours after its daily quota was
      exhausted (fixed in #3795). This needs an external account and egress path.

## Next Actions

- [ ] **Validate CDviz DB headroom, retention jobs and ingestion.** Confirm current
      free space is adequate, verify the retention jobs complete successfully, and
      confirm the collector is ingesting.
- [ ] **Investigate Langfuse Valkey latency and worker timeouts.** Its master
      shares the `ovh-ns103656` HDD with SeaweedFS; observe disk latency,
      Valkey fsync delays and worker socket timeouts while SeaweedFS vacuum is
      active and after it stops. Determine whether pacing vacuum or changing
      placement would help, and trace the timeout mechanism before changing it.
- [ ] **Make Mimir sizing and restart placement reliable.** Measure recovery
      resource and storage needs, reconcile VPA recommendations with local-volume
      placement, and check replay completeness: [issue #21932](https://github.com/agentydragon/ducktape/issues/21932).
- [ ] **Right-size metrics buffering by node.** The 30-day Alloy WAL window is
      intended primarily to preserve home-node scrapes during a home internet
      outage; evaluate shorter windows for OVH and other nodes based on their
      expected outages and recovery needs. Check how per-node buffering interacts
      with Mimir's tenant-wide out-of-order window and verify delayed home-node
      samples still reach queries after replay and block shipping.
- [ ] **Complete host firewall hardening.** Cilium host ingress policies are
      enforced on all seven Talos nodes. Keep public Kubernetes API access on
      TCP 6443 initially; revisit source restrictions after client paths are
      inventoried. Cilium's host policy matches Nebula source IPs on public
      interfaces too; verify or add underlay anti-spoofing before trusting
      those identities. Cilium IPv6 is disabled while host IPv6 is enabled;
      verify IPv6 exposure and implement IPv6 ingress protection independently.
      Canary binding the LINSTOR satellite to its Nebula address (including
      startup when Nebula is unavailable); verify controller connectivity and
      storage health before rolling the change across nodes.
- [ ] **Converge the retired Proxmox CSI role.** The bootstrap plan proposes
      deleting `proxmox_virtual_environment_role.persistent["csi"]`, but
      `prevent_destroy` blocks it. Check remaining Proxmox ACL references and
      retain or retire the role through a reviewed state transition without
      removing the protection from persistent auth. Then review a full plan,
      including the obsolete Nebula certificate-generation state records.
- [ ] **Create retained off-site copies for GitLab archives and Grocy backups.**
      GitLab Toolbox archives live in SeaweedFS; copy them beyond its OVH failure
      domain (B2, R2 or OVH Object Storage). Grocy's current `rsyncTLS` backup uses
      `copyMethod: Direct` with one destination PVC (`cdk8s/grocy/app.py`). During the
      2026-06-03 `grocy-vallejo` reprovision, both scheduled and precautionary copies
      captured an empty source; earlier data survived only in an orphaned local-path
      directory. Use versioned retention so an empty source cannot replace the last
      usable restore point. A second PVC in the same failure domain is not offsite.
      See <lessons_learned/2026_06_02_seaweedfs_volume_loss_ovh_rename.md> and the
      <plans/cluster_backups_to_gdrive.md> Restic/Drive design.
- [ ] **Decide whether observability storage stays on SeaweedFS**. Loki,
      Mimir, and Tempo all lost data in the rename. If those backends are
      supposed to survive node-rotation incidents, they should live on
      off-cluster object storage (B2 / R2 / OVH Object Storage / etc.)
      rather than home-hardware SeaweedFS.
- [ ] **Derive the Nebula mesh roster from cluster Node labels** instead of the
      static `nebula-mesh.json`, so a node rename stops requiring edits to a fixed
      list of files.
- [ ] **Test CNPG full self-recovery from node failure** in a controlled setup.
      The 2026-06-02 node renames had mixed results: `airlock-db` recovered to 2/2 in
      about 70 minutes, while `atuin-db`, `plaid-mcp-db`, `props-db` and `forgejo-db`
      stayed at 1/2 for over two hours with replacement Pods Pending and replica PVCs
      absent. Manual pod recreation triggered a fresh recovery in about five minutes.
      Suspected: the operator restarted six times in 54 minutes during pilot-4 cleanup,
      interrupting reconciliation after Pod creation but before PVC creation. Unconfirmed;
      reproduce without API-server pressure.
- [ ] **Restore SDR kustomization** — add or unsuspend the SDR Flux Kustomization in the
      central cdk8s chart once the radio hardware is set up at the new place.
- [ ] Repoint Talos containerd mirrors (`machine.registries.mirrors` in
      `terraform/main/infrastructure.tf`) at `oci-cache`; machine-config changes reboot nodes,
      so use the maintenance procedure in <../k8s/oci-cache/README.md> § Node-level pull-through.

- [ ] **Token availability after cluster reprovision**: `authentik-jwt-rotation` checks
      hourly but normally mints only when the stored token has 24 hours or less remaining
      (about every 44 days). The current phases in <../bootstrap.py> do not invoke the
      rotator; decide whether reprovision needs an immediate mint and, if so, trigger one
      after the rotator is available. Separately decide whether bootstrap or session
      startup should make the newly minted token available before the rotator's Git
      commit/push and local re-source cycle.
- [ ] Decouple wyrm2 from tofu: `proxmox_virtual_environment_vm.wyrm2` in the same TF root as the cluster means
      any `tofu apply` risks rebooting wyrm2 (the machine running tofu). The `--exclude`
      flag is a workaround but error-prone. Options: separate TF root for wyrm2, or manage
      wyrm2 VM config purely via NixOS/Proxmox API (no terraform). See postmortem
      `cluster/docs/lessons_learned/2026_04_01_cluster_nuke_postmortem.md`.
- [ ] Move Flux to a Talos inline/extra manifest.
      Cilium stays as `null_resource.cilium_bootstrap` (helm CLI) because it is large
      and easier to manage after the k8s API is reachable. Gateway API CRDs could move
      to `extraManifests` (URL fetch) but currently also use `null_resource` for
      consistency with Cilium.
- [ ] Consolidate tofu plan prerequisites — credentials are now SOPS-managed
      (`shared/cluster-tokens.yaml`, `credentials.sops.yaml`) and auto-decrypted by
      `cluster/.envrc`. Remaining gaps: - `kubeconfig`: written to `terraform/main/kubeconfig` only after
      `tofu apply`; must be manually copied before the kubernetes provider
      can plan - `talosconfig.yml`: similarly written by `tofu apply`; empty stub in
      checkout, real copy lives in `terraform/main/` on wyrm2 after bootstrap - `PG_CONN_STR`: password from SOPS, but ClusterIP lookup needs `kubectl`
      (falls back to `localhost:15432` port-forward)

- [ ] Finish Authentik provider ownership consolidation
      ([#987](https://github.com/agentydragon/ducktape/issues/987)): move the remaining
      application providers to Terraform while preserving each backend's supported
      authentication model. Keep identity-aware proxy providers for backends without
      native OIDC.
- [ ] Authentik cache/channels offload: design a Redis-based replacement for the current
      Postgres-backed cache/channels path (`django_postgres_cache`,
      `django_channels_postgres`) without regressing single-node-failure resilience on the
      OVH side. Decide whether this needs HA Redis/Sentinel, an acceptable degraded mode,
      or a different architecture before wiring Authentik to use it. Re-measure steady-state
      Postgres connections afterward before deciding whether any DB limit or
      worker-concurrency changes are still needed.
- [ ] Enable systemd watchdog for kubelet on NixOS workers (`WatchdogSec=` in kubelet
      service unit) — restarts kubelet if it deadlocks
- [ ] Confirm DCGM/Mimir captures run-up telemetry over a full RTX 5090 fall-off cycle
      before retiring the local-CSV `gpu-monitor.nix` poller. `DCGM_FI_DEV_XID_ERRORS` is
      unsupported on these cards; Xid-79 events are captured through journal → Loki.
      Optional DCGM experimental-XID and per-GPU PCIe AER work are tracked in
      `cluster/k8s/TODO.md` (see `debug/atlas/gpu_lockup_20260718/followups.md` #4).
- [ ] Roaming laptops: resume and restrictive-NAT checks, then alert routing cleanup.
      <plans/roaming_nodes.md>
- [ ] Finish the file-sync evaluation and choose a storage target before deployment:
      <plans/file_sync_evaluation.md>.
- [ ] Enable roaming-tolerant workloads on rugged (`grocy`, `props`/`props-registry`).
      `proxmox-proxy` likely belongs on `optiplex` rather than a roaming laptop —
      decide placement before moving it.
- [ ] Review Goldilocks VPA memory requests on HIL pods. The grocy-sf scheduling
      incident recorded 97% of HIL worker memory requested despite 65–78% actual use.
      Source now defaults `auto` VPA namespaces to `controlledValues: RequestsOnly`
      (<../cdk8s/namespaces.py>), so VPA leaves manifest limits unchanged; it does not
      bound memory requests. Review the workloads whose requests still threaten scheduling
      and set evidence-based `minAllowed`/`maxAllowed` policies where useful.
      Decide separately whether noncritical workloads should use `Initial`; consider a
      descheduler only if measured post-right-sizing placement still needs rebalancing.
- Observability follow-ups:
  - [ ] **Host log capture**: Talos service and kernel logs reach Loki through
        `alloy-talos`, independent of `talosctl`
        (<../cdk8s/monitoring/docs/alloy.md>). Add `boot_id`, `talos_service` and
        `source` labels to select a boot's last logs without parsing each line.
  - [ ] **Split Loki write path by region**: Proxmox node logs write to a
        Proxmox-local object store, OVH node logs write to OVH SeaweedFS.
        Avoids cross-site traffic for log ingestion. Grafana queries both.
- [ ] Re-enable MFA (TOTP/WebAuthn) once device enrollment is set up
- [ ] Wire `cluster/scripts/check_authentik_login.py` into bootstrap/CI
- [ ] Proxy outpost HA: shared session storage (1 replica limit, sessions in `/dev/shm`)
- [ ] Airlock OAuth: upgrade Google scopes (requires new operator consent) — `calendar`, `gmail.send`,
      `gmail.compose`, `drive`, `spreadsheets`
- [ ] Airlock OAuth: add readonly scopes — Photos and Forms (Tasks and Slides are already
      configured in <../cdk8s/airlock.py>)
- [ ] Proxmox: configure its native OIDC realm against Authentik and remove the Authentik
      forward-proxy provider. Retain the nginx transport relay for upstream TLS,
      reachability, and noVNC/xterm.js WebSockets unless Gateway API is separately proven
      to replace all three safely.
- [ ] Proxmox SPICE proxy routing via cluster ingress
- [ ] OpenClaw: narrow the `trustedProxies` source from `10.0.0.0/8` to the
      Authentik outpost source(s); the shared gateway config already uses native
      `trusted-proxy` auth and an `agentydragon` user allowlist.
- [ ] Ollama: per-user auth (Authentik JWTs or LiteLLM proxy)
- [ ] LiteLLM: `ollama/` provider drops `tool_calls` — use `openai-chat` variants for now
- [ ] ActivityWatch: replace the static egress-substituted read bearer with a
      rotator-issued short-lived token. Keep the current static bearer until the
      rotator handoff is designed.

## Operational Hardening

### Kyverno GitOps Enforcement

Deployed in Audit mode (`require-gitops` ValidatingPolicy, 3 admission-controller replicas).

- [ ] Switch to `Enforce` after validation
- [ ] Generic operator exclusion (skip resources with `ownerReferences`)
- [ ] Image registry allowlist (`ghcr.io`, `docker.io`, `registry-gitlab.allegedly.works`, `quay.io`)

### Flux HelmRelease Drift Detection

- [ ] Audit which HelmReleases are safe for `spec.driftDetection.mode: enabled`.
      Keep it off where another controller legitimately mutates Helm-managed fields
      (for example HPA/VPA scaling, sidecar injection, or security defaults).

### Cilium Mutual Authentication

- [ ] Investigate the SPIRE timeout on Talos bootstrap; if resolved, test Cilium mutual
      authentication policies before enabling them.

### OpenTofu State Backend

State backend record: <decisions.md> § "OpenTofu State Backend".

- [ ] Eliminate port-forward for non-workers. Cilium Gateway API does not support TCPRoute
      ([cilium#21929](https://github.com/cilium/cilium/issues/21929)). Options when available:
      TCPRoute + NodePort, or TLS passthrough (like `kube-api-proxy` TLSRoute pattern).

### SOPS-encrypt talosconfig and kubeconfig

- [ ] Store `terraform/main/talosconfig.yml` and `terraform/main/kubeconfig` in SOPS
      instead of plaintext local files. These contain cluster admin credentials and
      should not be unencrypted on disk.

### etcd Backup

- [ ] Deploy [talos-backup](https://github.com/siderolabs/talos-backup) with age
      encryption to S3.

### CNPG Backup Strategy

Scope: single-instance Proxmox CNPG clusters (`firecrawl`, `inventree`, `tandoor`) and
SeaweedFS-hosted backups. `matrix-db` and `props-db` are outside this gap after moving
to 2-instance OVH-HA clusters (<cnpg_conventions.md> § Current Compliance).

- [ ] Set up and restore-test a `pg_dump` pattern for single-instance Proxmox CNPG
      clusters, writing to OVH-hosted storage or object storage.
- [ ] Extend barman-cloud backups (`cdk8s/cnpg/backup.py`) to the clusters still
      without them. `seaweedfs-filer-db-ssd` cannot back up into
      the SeaweedFS it is the filer of, so it waits for an off-site store.
- [ ] Copy SeaweedFS-hosted CNPG backups outside the OVH failure domain and test a
      restore from that copy.
- [ ] Verify Proxmox ZFS auto-snapshot schedule covers CNPG data directories

### CiliumNetworkPolicy Rollout

- [ ] Continue default-deny coverage with the remaining namespaces below.

**Priority 2 -- Application services**:

- [ ] Ollama, Grafana, Alertmanager, GitLab, Tempo, Langfuse, Headlamp

**Priority 3 -- Remaining**:

- [ ] Cert-Manager, Metrics Server, ESO webhook, Props, Nix cache

### Pod Security Standards

- [ ] Apply `restricted` PSS labels to app namespaces, starting in `warn` and promoting
      to `enforce`; keep system namespaces `privileged`.

### Scheduling and stateful workload resilience

The June 2026 SeaweedFS eviction and DNS race is documented in
<lessons_learned/2026_06_19_seaweedfs_descheduler_dns_race_crashloop.md>. Finish its
remaining follow-ups:

- [ ] Set a CNPG resource-request convention so database pods leave BestEffort
      (<cnpg_conventions.md>).
- [ ] Generalize the existing `stateful-infra` PriorityClass where needed.
- [ ] Review `cdk8s/descheduler.py`; measure before changing utilization or PVC filters.
- [ ] Add SeaweedFS self-FQDN init-wait protection for involuntary restarts.

### SLO Definitions

- [ ] Define and deploy SLOs for ingress (99.5%), DNS (99.9%) and Authentik (99.5%).

### Tooling evaluations

- [ ] Decide whether cluster OpenTofu needs a web UI; compare self-hosted options against
      requirements for plan review, apply permissions and state access. Candidates:
      Atlantis, Terrateam, Scalr, Spacelift, env0 and OpenTofu-native tools.
- [ ] Evaluate Tekton or Argo Workflows if Git-writing maintenance CronJobs need shared
      retry, dependency and failure-inspection behavior.

## Deferred ideas

- Shared Docker daemon for RBE image-layer reuse; the old measurement was ~46 s to load
  376 MB on disposable VMs and needs refreshing. The related CLI task is to drop the
  Bazelisk wrapper for BuildBuddy's `bb` CLI (which embeds bazelisk and reads
  `BUILDBUDDY_API_KEY`).
- Self-hosted Bazel remote cache on Proxmox storage if the hosted service becomes
  insufficient.
- Cilium Service Mesh or Istio ambient if Cilium mutual authentication and Gateway API
  prove insufficient; further CNPG HA beyond primary/standby.
- Future services: Jellyfin, the *arr stack and possible Paperless-ngx revival. File sync
  is tracked above.
- Automate `attic-cache-keys` SOPS Secret creation/rotation through GitOps Terraform.
- Revisit `BackendTLSPolicy` for internal HTTPS in light of
  [Cilium issue #31352](https://github.com/cilium/cilium/issues/31352); the kube-api
  proxy currently uses nginx (<lessons_learned/2026_04_25_kubeapi_backend_tls.md>).
- RWX shared Piraeus storage: <plans/piraeus_production.md>.

## Related Documentation

- <bootstrap.md>
- <troubleshooting.md>
