# Cluster K8s TODO

Audit findings deferred for later.

## Optional authenticated monitoring

- [ ] If a service can pass its public health check while signed-in requests fail,
      consider adding a read-only [Gatus check](../cdk8s/gatus/config.py) for that
      workflow. Use a dedicated monitoring credential with only the access it needs.

## GitLab Toolbox backup scratch space

- [ ] The Toolbox backup stages each archive in a node-local `emptyDir` (`toolbox-tmp`) on the node's
      HDD system disk, which also holds `/var/lib/containerd`. On 2026-12-19 it saturated
      `ovh-ns102453`'s `sda` for hours and stalled container creation there. Consider scheduling the
      backup on a node whose `emptyDir` storage is SSD, or giving `toolbox-tmp` an SSD-backed volume.
      Size it from the archive without the registry (`--skip registry` in `cluster/cdk8s/gitlab/app.py`).

## LiteLLM Crossplane provider pin

- [ ] Replace the pinned `agentydragon/provider-litellm` commit and
      `registry-gitlab.allegedly.works/agentydragon/ducktape/provider-litellm` package with an upstream
      release that clears stale `organization_id` state and preserves the planned
      sensitive `key_wo` value through Create and Update. Verify root-scoped Keys
      reconcile through read and update cycles before removing the private pin.
      Related upstream work: [provider-litellm PR #1](https://github.com/TheCodingSheikh/provider-litellm/pull/1).

## Study Casino database backups

- [ ] Rehearse a restore of `study-casino/study-casino-db` from its barman
      backups (`CnpgBackup` in `cluster/cdk8s/study_casino/app.py`) before
      relying on them.

## ClickHouse `public_coder_analytics` user

- [ ] Retire the ClickHouse `public_coder_analytics` user and its
      `clickhouse-public-coder-credentials` Secret: `PUBLIC_CODER_USER` in
      `cluster/cdk8s/clickhouse/client.py`, the users block in
      `cluster/cdk8s/clickhouse/installation.py`,
      `cluster/k8s/clickhouse/cluster/public-coder-credentials.sops.yaml` and
      `test_public_coder_clickhouse_reader_contract`. Its consumer, Public Coder
      OpenClaw, is retired. First inspect what the account can do.

## Secret layout

- [ ] Restructure the flat agent token files under `secrets/` into clearer
      ownership folders (for example per-agent or per-rotator). Current
      rotators write paths like `secrets/*-k8s-jwt.yaml`; keep `.sops.yaml`,
      home-manager modules, and rotator configs in sync when moving them.

## Mobile Nebula phone followups

- [ ] Wire the phone into ActivityWatch: a phone-specific exporter/importer
      feeding the bearer-gated write route with the same idempotent,
      provenance-preserving semantics as the desktop importer
      (<../docs/activitywatch/README.md>).
- [ ] Allow SSH from the phone to mesh machines such as `wyrm2`; verify the
      phone has an SSH client/key path, host SSH/firewall policy allows the
      phone's Nebula identity or `10.42.0.50`, and access stays key-only.
- [ ] Consider running an SSH daemon on the phone for emergency access back to
      the device, probably via Termux/OpenSSH, with explicit keys and a clear
      power/background-execution story.

## Proxmox drift watch

`cluster/generated/infra-drift/` plans the OVH half of `cluster/terraform/main` and
deliberately leaves the Proxmox resources out: the `proxmox` provider
authenticates as `root@pam!tofu`, a full-root API token, and putting that in a
tf-runner pod is a bigger step than the scoped OVH credentials the CR already
needs.

- [ ] Decide whether a narrower Proxmox principal can cover a plan-only
      refresh. `terraform@pve` with the `TerraformAdmin` role already exists in
      `persistent-auth.tf`; a read-only role (`VM.Audit`, `Datastore.Audit`,
      `Sys.Audit`) would be narrower still, but it has to be able to refresh
      `proxmox_virtual_environment_{vm,role,user,user_token}`.
- [ ] Then extend `infra-drift`'s `spec.targets` with the two VMs and the
      persistent role/user/token, and plant the token as
      `infra-drift-proxmox-token`. `proxmox_virtual_environment_vm.wyrm2` is
      the highest-value target — `proxmox-vms.tf` says its PCI passthrough is
      applied by hand with `qm` and the file "keeps TF in sync", which is
      precisely the divergence nothing watches.
- [ ] Two unknowns to settle when doing it: the provider declares
      `ssh { agent = true }`, and whether it tolerates a missing
      `SSH_AUTH_SOCK` at configure time is untested; and pin
      `rebuild_image = false` in the CR's `vars`, since `module.wyrm2_image` is
      a dependency of the wyrm2 VM and `true` puts an SSH-to-Proxmox check and
      a `nix build` in the graph.

## OpenTofu full plans

- [ ] **Unblock clean full OpenTofu plans.** Targeted Talos plans converge, but a
      no-target `tofu plan` still stalls during provider refresh even after regenerating the
      ignored `terraform/main/kubeconfig` with `https://api.allegedly.works:6443`. Identify the
      blocking provider and restore a bounded full-plan path before relying on global drift
      output for a rollout gate.

## Missing CiliumNetworkPolicy

Most services lack network policies. Tracked in <../docs/plan.md> § "CiliumNetworkPolicy Rollout".

**Proxy-mode services** missing the required NetworkPolicy restricting ingress
to the authentik shared proxy outpost pod (<../docs/sso.md> § "Proxy-mode NetworkPolicy"):
proxmox.

**Critical unprotected services** (no NetworkPolicy at all):
external-secrets.

## VPA memory audit — are these limits really needed?

Goldilocks VPA was moved to `controlledValues: RequestsOnly` after the
2026-08-09 LiteLLM outage (VPA scales limits in proportion to requests, which
collapsed the CPU limit to 150m and made cold start impossible). Limits are now
whatever the manifest declares. Goldilocks has no cluster-level setting for
this, so the cdk8s Namespace helper defaults auto-mode namespaces to a
`RequestsOnly` resource policy at generation time. Hand-written parked
namespaces declare the same policy explicitly.

A namespace declaring any policy of its own opts out of that default and must
specify `controlledValues` for its container policies (`airlock`, `langfuse`).

That exposed a second problem: **several containers declared a memory limit below
what they actually use**, and only VPA silently raising the ceiling kept them
alive. Each was raised to clear VPA's observed upper bound, tagged
`TODO(vpa-memory-audit)` at the site. Raising them was the safe move, not
necessarily the right one — several of these numbers look like leaks, not
working sets.

Worth investigating before treating the new ceilings as correct, roughly in
descending order of "that can't be right":

- [ ] `haku-console` server — 512Mi → 3Gi, VPA saw 1.29Gi for a static-file +
      API server.
- [ ] Remaining, smaller: `grocy` mcp-base server (256Mi → 768Mi), `tana-mcp`
      firebase-resigner (128Mi → 256Mi), `tana-mcp-facade` server (256Mi →
      512Mi), `props` (1Gi → 1.5Gi), `activitywatch` readonly-proxy (64Mi →
      128Mi).

Follow-up on the mechanism itself:

- [ ] Add a `cluster/validation` check that rejects unknown
      `goldilocks.fairwinds.com/*` annotation keys. `cpu-min` was invented
      twice (`litellm` #3856, `langfuse`), goldilocks ignored it silently both
      times, and the litellm one was only discovered by the outage it failed to
      prevent.

## SecurityContext

Talos enforces `baseline` Pod Security Standards by default via PSA.
Explicit `securityContext` on Deployments is defense-in-depth. Low urgency.

Missing securityContext: ollama, grocy-sf, grocy-vallejo, proxmox-proxy,
tana-mcp, props, atuin.

## SeaweedFS operator keeps `Bucket` placement rules after delete

Upstream operator bug: deleting a `Bucket` with `spec.placement` leaves its
`fs.configure` path rule in the filer. Observed 2026-12-19 on operator 1.0.46: rule still
present 70 s after delete, then removed by hand. Upstream `master` (chart 1.0.50) has the
same gap: `handleDeletion` in `internal/controller/bucket_controller.go` only calls
`DeleteBucket`. Clearing `spec.placement` on a live bucket doesn't remove the rule either.
Whether upstream tracks it is unchecked (GitHub search timed out).

- [ ] Check for an upstream issue or PR; file one if none.
- [ ] When retiring a placement-pinned bucket, run
      `fs.configure -locationPrefix=/buckets/<name>/ -delete -apply` in `weed shell`.
- [ ] Decide whether to set `placement` explicitly on every `Bucket` instead of cluster
      defaults. Needs `placement` on the wrapper in
      `cluster/cdk8s/providers/seaweedfs/bucket.py`; check what a new path rule does to
      data already written first.
- [ ] Attic move to an SSD-tier bucket (#26402) is the first bucket to use
      `placement.diskType: ssd`; a throwaway bucket on 2026-12-19 confirmed objects land on
      the SSD volume servers (filer write, not S3).

## SeaweedFS: per-bucket I/O on each volume server

SeaweedFS exposes no per-collection (= per-bucket) I/O metric on volume servers, so
"node X, disk Y: N MB/s to bucket B" can't be measured. Checked 2026-12-19 against live
Mimir and upstream `weed/stats/metrics.go` on `master`: `SeaweedFS_volumeServer_request_total`
is `{type, code}`, `request_seconds` and `handler_total` are `{type}`, and the `dat_read_*`
metrics are `{mode}`-style. `collection` appears only on volume counts, read-only counts,
`total_disk_size` and `vacuuming_dropped_needles`. The S3 gateway's `bucket` labels are
logical and carry no node.

Interim: the `volume-io` dashboard
(`cluster/cdk8s/monitoring/dashboards/volume_io.py`) attributes disk I/O per volume replica
and PVC. SeaweedFS volume servers are one row each there, and S3 per-bucket traffic sits
beside them, labelled not disk I/O. The patch below is what would split those rows by bucket.

### Upstream PR: per-collection request and byte counters on the volume server

Everything below comes from reading `master` on 2026-12-19; nothing was built or run.
Our pin is `chrislusf/seaweedfs:4.59` (`cluster/cdk8s/seaweedfs/cluster.py`); re-read the
code at the tag you branch from, since line numbers will have moved.

Design (additive; existing metrics and their label sets stay untouched):

- Two new counters in `weed/stats/metrics.go`, namespace `SeaweedFS`, subsystem
  `volumeServer`, next to `VolumeServerRequestCounter`, each registered in `init()` with
  `Gather.MustRegister(...)`:
  - `collection_requests_total{collection, type}`, where `type` is the HTTP method as in
    `request_total` (`GET`, `PUT`, `POST`, `DELETE`).
  - `collection_bytes_total{collection, direction}`, `direction` being `read` or `write`
    (needle data bytes, not wire bytes).
- Do not add `collection` to `request_total` or `request_seconds`: it changes a label set
  that existing dashboards and alerts use, and multiplies the histogram's series.
- Resolve the collection where the handler already has the volume:
  - Reads, `GetOrHeadHandler` in `weed/server/volume_server_handlers_read.go`: the volume id
    is parsed near `:218`, the local-volume check is near `:232`, and `onReadSizeFn`
    (`:255`) already receives the needle size. Count bytes there. Look up the collection
    with `vs.store.GetVolume(volumeId)`, or `vs.store.FindEcVolume(volumeId)` for erasure
    coded volumes.
  - Writes, `PostHandler` in `volume_server_handlers_write.go` (volume id parsed near
    `:85`): count the stored data size after a successful write.
  - Deletes, `DeleteHandler` (near `:159`; it already calls `FindEcVolume` near `:175`):
    count the request only.
  - Skip the proxy and redirect branches of the read handler (near `:82`-`:182`): that
    volume is not on this server.
  - Unknown volume: collection `""` is acceptable, but decide this with the maintainers
    rather than silently.
- Replicated writes reach each peer as normal `PUT`/`POST` requests, so each node counts
  them. Open question for the PR: whether a `replicate` marker label is worth doubling
  the series. It would separate origin writes from replica writes; leave it out first.

Work items:

- [ ] Search upstream for an existing issue or PR first. GitHub search timed out from this
      machine on 2026-12-19, so this is unchecked. Also search for `request_total` consumers
      in the repo (shipped Grafana dashboards, metrics docs) to update alongside.
- [ ] Fork, branch from the `4.59` tag (or `master` if the maintainers prefer), read
      `CONTRIBUTING`/PR template, find how existing `weed/server` handler tests are
      written, and follow that pattern.
- [ ] Open an issue with this design and the evidence below before the PR, since it adds a
      metric family. Say that per-bucket physical I/O cannot be measured without it.
- [ ] Implement the two counters and the hooks above (estimated 60-100 lines plus a test).
- [ ] Test: in a volume-server test, write, read and delete needles in two collections and
      assert both counters per collection with `prometheus/testutil`. Include an EC
      volume and a read of a volume the server does not hold, if existing fixtures allow.
- [ ] Measure overhead: the lookup takes the store lock per request. Run an existing
      volume-server benchmark, or a local `weed benchmark`, before and after, and put the
      numbers in the PR. If a maintainer objects to cardinality, offer a volume-server flag
      that turns the counters on.
- [ ] Submit the PR. Link the issue and state what the metric does not measure: physical
      IOPS, page cache, vacuum, index writes.

Evidence for the issue (observed 2026-12-19):

- Live Mimir: `SeaweedFS_volumeServer_request_total` has labels `code`, `type` only;
  `handler_total` and `request_seconds_*` have `type` only.
- Upstream `weed/stats/metrics.go`: `collection` is on `volumeServer_volumes`,
  `read_only_volumes`, `total_disk_size`, `vacuuming_dropped_needles` and the master's
  volume-layout gauges, and on no volume-server I/O counter.
- The S3 gateway has `bucket` labels (`s3_request_total`, `bucket_traffic_*`) but they
  carry no node or disk.

After it lands and we upgrade the volume servers:

- [ ] Scrape check: the new series appear on all six volume servers for every collection.
- [ ] Add a "SeaweedFS volume servers by bucket" section to the `volume-io` dashboard:
      per node and bucket request rate and bytes from the new counters. Estimate each
      volume server's LV I/O per bucket by the bucket's share of the counters, and label
      it an estimate: counters are logical, and page cache and vacuum skew the split.
- [ ] Remove the interim note above and the "not disk I/O" caveat on the S3 bucket panels
      where the new panels replace them.

## Attic: database pool timeouts

From about 07:00 UTC on 2026-12-19 the `attic-next` log shows `Failed to acquire connection
from pool: Connection pool timed out` and 500 responses after 30 s (10 lines in the 07:00
hour, 78 at 08:00, 18 in the first 25 minutes of 09:00; none from 03:09 to 07:00). The pool
is not configurable: Attic's `[database]` section has only `url` and `heartbeat`, and the
server calls `Database::connect(&url)` with the defaults (10 connections, 30 s acquire
timeout). Postgres allows 100 connections and 11 were in use.

Hypothesis, from `server/src/api/v1/upload_path.rs` and not observed: a chunked upload
finishes in one transaction, so a few large NARs (up to 89k chunks) finishing together can
hold all 10 connections. A calm-period sample (1 Hz `pg_stat_activity`, 09:30) showed 10
mostly idle connections, at most 2 active and no transaction older than 2 s; it did not
catch a burst.

- [ ] Catch a burst: sample `pg_stat_activity` during a CI-heavy window, line it up with
      the error timestamps, and confirm what holds the connections.
- [ ] If it stays annoying, scale out. The server is stateless now that chunks live in S3.
      Attic has `--mode` values `api-server`, `garbage-collector`, `db-migrations`,
      `garbage-collector-once` and `check-config` besides `monolithic`: run N `api-server`
      replicas (each adds 10 connections, so 3 would use 30 of 100), one
      `garbage-collector`, and migrations as a Job. Today `attic-next` is one `monolithic`
      replica with the `Recreate` strategy, and the rotator and bootstrap Job exec into
      `deploy/attic-next`.
- [ ] Or look at another cache. Candidates that turned up in a 2026-12-19 search, not
      evaluated: Cachix (hosted, with a self-host option), Cloudsmith, JFrog Artifactory
      and Attic forks. What to keep: redirects to presigned URLs, chunk dedup (Attic holds
      1.3 TB of NARs in 44 GB), per-cache tokens and signing keys, and the push concurrency
      CI generates.
- [ ] Upstream: our image is the newest published one (`latest`, digest `18574aba…`, code
      unchanged since at least 2025-09-24), but `main` is 48 commits ahead (to 2026-07-06)
      with no image. They include the SeaORM 2.0 migration, graceful shutdown on SIGTERM
      and S3 adaptive retry. Read the SeaORM change for pool behavior before assuming it
      helps. nixpkgs has a build from `main` (`attic-0-unstable-2026-07-06`). A newer server
      may migrate `attic_s3` irreversibly.

## Slim down `authentik-jwt-rotation` image

- [ ] 2026-06-18: Revisit `authentik-jwt-rotation` image contents. It still
      bundles shell tools like `curl`/`git`; consider moving to the standard
      Python image pattern with `pygit2` and certifi/CA-certs, matching the
      other pygit2-based images, and remove the extra package cruft.

## Gateway: `allowedRoutes` Selector (belt-and-suspenders; deferred)

Agent self-exposure — an HTTPRoute in any namespace attaching to the public gateway and
bypassing Authentik (`cluster/cdk8s/gateway.py`'s listeners are all `allowedRoutes:
namespaces: from: All`) — is **already fenced**: the `restrict-agent-gateway-routes`
ValidatingAdmissionPolicy denies route and Gateway writes in the agent namespaces, and
`haku-sandbox-admin` and the `claude-sandbox` `admin` Role omit `httproutes`/`gateways`
anyway. So the hole the agent-authored Haku UI (`haku/console/docs/containment.md`) relies
on staying closed is closed. What's left is the gateway-layer belt-and-suspenders:

- [ ] **Still want the `allowedRoutes` Selector eventually** (at the gateway layer
      itself, not only via a per-namespace deny). Deferred because:
      (a) Cilium bug [#42159](https://github.com/cilium/cilium/issues/42159) — per-listener
      `allowedRoutes` bleeds across listeners in this setup; (b) the kube-API routes live in
      the built-in `default` namespace (and a flux-system route) with no in-repo `Namespace`
      manifest to carry a selector label. Revisit if/when #42159 is fixed and there's a
      clean way to label those built-in namespaces — then switch listeners to
      `from: Selector` and the denylist becomes redundant.

## Haku `haku-ui` / workloads pipe — hardening follow-ups

The `cluster/generated/haku/workloads/` Flux pipe and the `haku-ui.allegedly.works`
Authentik route work; these tighten them (operator-approved as follow-ups):

- [ ] **Bound tofu-state lock retries.** PostgreSQL keepalives
      (`cluster/cdk8s/tofu_state.py`) detect a dead runner's session in about
      two minutes. Consider a bounded Terraform `tfstate.lockTimeout` to reduce
      retry churn, then failure-test runner node loss. RCA and recovery matrix:
      `cluster/docs/lessons_learned/2026_07_11_tofu_pg_orphaned_session_lock.md`.

## Ship atlas's host journal to Loki

Every k8s node already ships its host logs: Talos service and kernel logs and NixOS journals
(<../cdk8s/monitoring/docs/alloy.md>). Talos boot-id/source labels remain open in
<../docs/plan.md> § "Host log capture". Broader GPU detect/quantify plan:
<../../debug/atlas/gpu_lockup_20260718/followups.md>.

- [ ] **atlas host journal** — the remaining log gap. atlas is the Proxmox/PVE hypervisor,
      **not a k8s node**, so no in-cluster DaemonSet can reach its journal. Ship it with a
      host-level Alloy systemd unit on atlas pushing to Loki over the Nebula mesh
      (needs a mesh-reachable `loki-write` endpoint — `*.svc.cluster.local` doesn't resolve
      off-cluster). This is host config (Ansible), not the k8s GitOps tree. Lower value than
      the guest since the authoritative Xid source is the wyrm2 **guest** journal, not the
      host.

## GPU metrics (DCGM) — follow-ups

DCGM exporter is live on wyrm2 (`cluster/cdk8s/dcgm_exporter/`) and feeding Mimir:
power/temp/clocks, **PCIe replay counters** (`DCGM_FI_DEV_PCIE_REPLAY_COUNTER` — gpu1
already shows replays, the marginal-link canary), ECC, thermal/power violations. Remaining:

- [ ] **`DCGM_FI_DEV_XID_ERRORS` is not exported** on these consumer GeForce RTX 5090s.
      It's in the custom counter set (`cluster/cdk8s/dcgm_exporter/counters.py`), but DCGM
      silently drops field 230 on these cards (no value / unsupported). So there is **no
      XID-as-a-metric** despite the plan's intent.
      Mitigation already in place: the authoritative Xid-79 signal is captured via the
      **journal → Loki** path (`{job="systemd-journal"} |~ "Xid|fallen off the bus"` on
      wyrm2). Optional improvement: try DCGM 4.x's experimental
      `DCGM_EXP_XID_ERRORS_COUNT` collector (separate from field 230) — needs the
      experimental-collectors flag/config on the exporter; verify it actually populates on
      GeForce before relying on it.
- [ ] **Retire `nix/nixos/modules/gpu-monitor.nix`** (the local-CSV poller on wyrm2) once
      the DCGM metrics in Mimir are confirmed to cover the run-up telemetry over a full
      fall-off cycle. Don't remove it before then — it's the only "before" archive.
- [ ] **Per-GPU PCIe AER correctable-error scrape** (followups doc #4). AER counters are
      present inside the wyrm2 guest (`/sys/bus/pci/devices/0000:0{1,2}:00.0/aer_dev_correctable`).
      DCGM's PCIe replay counter already covers the marginal-link canary, so this is
      optional; a small textfile/exporter DaemonSet reading `aer_dev_*` would add the raw
      AER counts.

## Alloy: syslog on the host network

- [ ] Fold `alloy-syslog` (optiplex `hostPort` 514/1514 into a pod-network Deployment) into
      `alloy-talos` on optiplex, listening on the LAN address on the host network like the other
      node-local collectors.

## Alloy `allow_arbitrary_file_access`: decide the residual components

Native scrapes in `cluster/cdk8s/monitoring/config.alloy` cover apiserver and kubelet,
and clearing the spurious token fixes coredns. The remaining consumer of
`bearerTokenFile` rejected by Alloy is `volsync-system/volsync`; it is emitted by the
volsync chart, so kube-prometheus-stack values cannot reach it. The
`kube-controller-manager` and `kube-scheduler` ServiceMonitors are disabled while their
Talos metrics endpoints remain loopback-only.

`allow_arbitrary_file_access = true` on `prometheus.operator.servicemonitors` would fix
the token rejection for volsync, but it cannot make the central Alloy reach the
loopback-only control-plane endpoints. The control-plane rule alerts are disabled with
their ServiceMonitors so absent `up` series do not page.
Today that is close to free — only `monitoring-operator`, `kubevirt-operator`
and `seaweedfs-operator-manager-role` can write ServiceMonitors, and Alloy
mounts nothing but its own ConfigMap and service-account token — so the flag
would hand a hostile author only a credential they could already obtain.

- [ ] Restore controller-manager and scheduler metrics and alerts after
      [#8567](https://github.com/agentydragon/ducktape/issues/8567) selects and implements
      a valid loopback scrape topology; remove the temporary ServiceMonitor and alert
      disables in `cluster/cdk8s/monitoring/stack.py` and verify all control-plane nodes.
- [ ] `volsync`: a `postRenderers` patch on its HelmRelease, an upstream values
      knob, or the flag.
- [ ] Re-evaluate if Alloy ever mounts a Secret. The flag's low cost rests on
      it having nothing worth reading; that assumption is the tripwire.

## Haku egress: known gaps

`haku-sandbox` and `haku-gitlab-ci` reach the public internet only through Agentplane egress, as
the standing accounts their sidecars or the haku-gitlab-ci relay present; the force-proxy CCNPs
(`haku/namespace.py`, `haku_gitlab_ci/runner.py`) bound everything else to the cluster. Known wrong or
unverified around it (operator-facing summary: `haku/docs/security.md`):

- [ ] (Maybe later.) AnkiWeb sync has been off since the credentials moved to external-creds
      (2026-09-21, #7581). `ankiweb-credentials` exists only in `ducktape-flux` (its source), approved
      for `haku-sandbox` in `external_creds.py` but never mirrored there: `haku/workspaces.py` has no
      ExternalSecret for it. haku-anki references the Secret with `optional: true`, so it starts fine
      and its sync worker reports `disabled` (`GET /api/sync/status`) instead of failing loudly.
      Fix: ESO-mirror it into `haku-sandbox` like the other approved consumers (keys `email` and
      `password`, which the Deployment reads), restart Anki, and check the status leaves `disabled`.
      Before turning it on, know that the worker's first pass after boot does an automatic full upload
      when AnkiWeb's side is empty, so the collection is pushed to the dedicated AnkiWeb account
      straight away. Also consider dropping `optional: true` so a missing Secret is loud.
- [ ] Enforce at two layers. Agentplane egress enforces each account's host rules at L7, but its
      Pods have open 80/443 (`cilium.open_internet_egress` in `cluster/cdk8s/agentplane/egress.py`), so a proxy
      bug is not backstopped at L3/L4.
- [ ] Route cluster-internal traffic through the proxies too. The haku-gitlab-ci jobs
      (`_ENVIRONMENT` in `cluster/cdk8s/haku_gitlab_ci/runner.py`) set `NO_PROXY` to
      `*.allegedly.works`, `.svc.cluster.local` and `10.0.0.0/8`, so anything
      under the operator's own domains or the cluster network is reached with no proxy
      in the path and no allowlist applied.
- [ ] Allowlist DNS for the **sandboxes**, where the exfil channel actually is. Verified
      in-cluster 2026-08-04: the force-proxy CCNPs admit sandbox pods to kube-dns with a
      plain L4 rule and no `rules.dns`, so Cilium does not proxy their queries and they
      resolve anything (a probe pod in `haku-sandbox` resolved `example.com`, which no proxy
      rule admits). The fix belongs in the force-proxy CCNPs.
- [ ] Verify which pod is routed through which proxy. The force-proxy
      `CiliumClusterwideNetworkPolicy` selectors are unverified, and one that matches
      nothing bypasses the fence entirely.

## Jobs, CronJobs and init containers: when do they rerun?

Each one-shot task picked its primitive and its rerun trigger ad hoc, and nobody has
checked whether each reruns exactly when its inputs change. Reloader never reruns them
(`cluster/cdk8s/reloader.py` ignores Jobs and CronJobs).

- [ ] Inventory every Job, CronJob and init container with its inputs (image, ConfigMaps,
      Secrets, external state) and which of them must trigger a rerun.
- [ ] Stop `clickhouse-schema` depending on a manual name bump. The ClickHouse image bumps of
      2026-12-02 (#21374, #21740) changed the Job's immutable template without bumping
      `clickhouse-aiquota-schema-vN`, so Flux's dry-run failed (`Invalid`) until `v13`.
      Every future image bump repeats this. Likely fix: drop the version from the name and
      add `kustomize.toolkit.fluxcd.io/force: enabled` so Flux recreates the Job on a template
      change; the DDL is `CREATE DATABASE IF NOT EXISTS`, so reruns are safe. Then update
      the `schema.py` docstring, which tells people to bump the name.
- [ ] Check which rerun mechanism each actually has against what it needs:
  - a template change, with `kustomize.toolkit.fluxcd.io/force` recreating the Job:
    reruns on a hash-suffixed ConfigMap or image change, never on an unhashed Secret;
  - a versioned name (`clickhouse-aiquota-schema-vN`, `setup-gpt-oss-vN`): reruns only
    when someone remembers to bump it;
  - `ttlSecondsAfterFinished` plus Flux recreating the missing Job (the atuin and matrix
    provisioners): reruns every TTL whether or not anything changed;
  - a CronJob schedule; an init container, which reruns on every pod start.
- [ ] Choose the primitive per task: one-shot on change, periodic reconcile, per-pod
      precondition, or controller. Suspects: provisioners that must reapply a rotated
      Secret but only rerun by TTL or not at all; TTL reruns of work that only needs to
      happen on change; a task split across a Job and a CronJob (grocy's user-perms
      provisioner and reconciler).
- [ ] Check failure handling: idempotence, `backoffLimit`, `activeDeadlineSeconds`,
      history limits, and which failures page (`KubeJobFailed` on kept history).

## `descheduler` namespace

`cluster/cdk8s/descheduler.py` installs into `kube-system`, as it did before the cdk8s conversion;
no reason is recorded. `reloader` moved to its own namespace; consider the same here. A HelmRelease is
namespace-bound, so a move is an uninstall plus reinstall (a CronJob, so the gap is small). `rbac_chart`
binds the ServiceAccount through `NAMESPACE`; check `stateful_infra` and `piraeus_storage` for
references first. Keep `kube-system` if nothing needs the move; delete this entry either way.
