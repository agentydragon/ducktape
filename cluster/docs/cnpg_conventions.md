# CNPG Conventions

Rules for CloudNativePG database clusters in this cluster.

## Rules

### R1: All PostgreSQL must be CNPG

Every PostgreSQL database in the cluster must be a CloudNativePG `Cluster`
resource. No bare StatefulSets, Helm-bundled postgres subcharts, or custom
postgres deployments.

### R2: Allowed configurations

Only these CNPG cluster profiles are permitted:

| Profile             | Instances | Pin                                      | Storage                                            | Anti-affinity                      |
| ------------------- | --------- | ---------------------------------------- | -------------------------------------------------- | ---------------------------------- |
| **OVH-HA**          | 2 or 3    | `topology.kubernetes.io/zone: hil-ovh`   | HDD: `piraeus-hdd-local`; SSD: `piraeus-ssd-local` | required, `kubernetes.io/hostname` |
| **OVH-single**      | 1         | `topology.kubernetes.io/zone: hil-ovh`   | `piraeus-hdd-local`                                | n/a                                |
| **Proxmox-single**  | 1         | `topology.kubernetes.io/region: proxmox` | `piraeus-ssd-local`                                | n/a                                |
| **Optiplex-single** | 1         | `kubernetes.io/hostname: optiplex`       | `piraeus-ssd-local`                                | n/a                                |

**OVH-HA**: For services co-located with the SeaweedFS cluster on the OVH
nodes. Instances run on separate nodes.

**OVH-single**: The session archive uses one CNPG instance on a single-copy HDD
volume. Restic is the source of truth, but history present only in pruned snapshots
cannot be rebuilt from the remaining backups.

**Placement** (callers choose a `cluster.ClusterPlacement` preset): pod
anti-affinity is `required` on `kubernetes.io/hostname` for every OVH Cluster,
and the selected `cluster.ClusterPlacement` profile carries the node pin, storage
class, and control-plane tolerance together. Callers select one of these named
profiles rather than deriving scheduling eligibility from the storage-class
string:

- `cluster.OVH_PIRAEUS_SSD`: `HIL_OVH`, `piraeus-ssd-local`, with a
  control-plane toleration.
- `cluster.OVH_PIRAEUS_HDD`: `HIL_OVH`, `piraeus-hdd-local`, with the same
  control-plane toleration.

The Piraeus SSD profile allows scheduling onto the current OVH SSD pool nodes,
which are control planes. This is an explicit pairing, not a property inferred
from a class name. **Gotcha:** a local PV pins a running instance to its node;
before changing a profile's tolerance, check where its PV lives and rebuild the
instance on a schedulable node if needed.

**Proxmox-single**: For homelab services. Single instance co-located with the
app on Proxmox. Relies on ZFS for local reliability; no off-site
backup exists yet; a `pg_dump` CronJob pattern is a backlog item in <plan.md>.

**Optiplex-single** (`cnpg.OPTIPLEX_PIRAEUS_SSD`): for a database whose app is
pinned to the OptiPlex at home (Home Assistant's recorder), so writes stay
on-node. Recovery comes from barman-cloud base backups and WAL in SeaweedFS on
OVH, not from a replica.

**Why only these**: CNPG applies affinity uniformly to all instances (primary
and replicas). If a cluster spans regions, a failover can promote the remote
replica, causing all writes to cross the Nebula mesh indefinitely. Pinning
all instances to one site avoids this.

### R3: CNPG storage class follows the pin

OVH-HA uses `piraeus-ssd-local`, or `piraeus-hdd-local` for an HDD-backed DB.
Proxmox-single uses
`piraeus-ssd-local` on wyrm2. OVH-HA gets
replication at the CNPG level (2 instances on separate nodes);
Proxmox-single gets replication at the storage level (ZFS on the Proxmox
host). The selected `ClusterPlacement` keeps the node pin, storage class, and
control-plane tolerance explicit as one choice; changing storage topology
requires reviewing that profile and the bound PVs together.

For a multi-instance CNPG Cluster, each instance's Piraeus volume must have one diskful
copy (`placementCount: 1`), with instances on distinct nodes. Do not put the same
PostgreSQL replicas on a replicated StorageClass: `claude-session-sync-db` used
`piraeus-hdd-2` for one of three instances, producing four diskful copies for three
PostgreSQL instances ([#14932](https://github.com/agentydragon/ducktape/issues/14932)).
Use `piraeus-hdd-local` or `piraeus-ssd-local`, and verify actual LINSTOR placement as
well as the class. Changing the Cluster's StorageClass does not migrate existing PVCs;
replace instances safely, one at a time, while preserving recoverability. A singleton may
use replicated storage because it does not also replicate through CNPG.

### R4: `initdb.secret` must exist before the Cluster resource

CNPG reads `bootstrap.initdb.secret` only at cluster creation time to set
the database owner password. If the Secret doesn't exist yet, CNPG
auto-generates a random password and ignores the Secret when it arrives
later. This makes the SOPS-managed password useless.

In the kustomize `resources` list, always list the credentials Secret
**before** the Cluster manifest. Kustomize applies in list order.

### R5: Apps must be pinned to the same region as their DB

An app using a CNPG cluster must have its pods pinned to the same region
(`topology.kubernetes.io/region`) as the database. No floating apps with
pinned DBs or vice versa. This prevents cross-site write latency.

### R6: A cloned cluster still names its application database

A Cluster created by `pg_basebackup` or `recovery` keeps declaring `bootstrap.initdb`
with the cloned `database`, `owner` and credentials `secret` after promotion, as
`cluster/cdk8s/authentik/db.py` does. Without a `bootstrap`, CNPG defaults to `initdb`
database and owner `app` and keeps using them after creation: the metrics exporter runs
its default queries against that database, and the primary's instance reconcile sets that
owner's password from the secret. When the role does not exist, that reconcile fails and
skips every later step.

### R7: CNPG VPAs are recommendation-only

A VPA targeting a CNPG `Cluster` must use `updateMode: Off`. Do not use VPA
admission or eviction modes, including `Initial` and `Recreate`, for its instance
Pods. CNPG owns the Pod specification and orchestrates database-aware rolling
updates; a VPA can change admitted resources without changing the Cluster's
declared resources, and VPA eviction bypasses CNPG's switchover sequencing.

The [Cluster builder](../cdk8s/cnpg/cluster.py) sets
`goldilocks.fairwinds.com/vpa-update-mode: "off"` on the Cluster itself. This
annotation overrides the namespace mode. Before granting Goldilocks permission
to list Clusters in a namespace, verify it on **every** live Cluster there,
including any restored outside GitOps.

Use VPA recommendations as sizing evidence, then set requests through the CNPG
`Cluster` and, for the backup sidecar, its Barman `ObjectStore` configuration.
The VPA 1.7.1 recommender skips init-container metrics, including restartable
Barman sidecars, so size those separately. [CNPG 1.30 VPA guidance](https://cloudnative-pg.io/docs/1.30/resource_management/#integration-with-the-vertical-pod-autoscaler-vpa) · [VPA 1.7.1 recommender](https://github.com/kubernetes/autoscaler/blob/vertical-pod-autoscaler-1.7.1/vertical-pod-autoscaler/pkg/recommender/input/cluster_feeder.go)

## Changing database requests

Changing `Cluster.spec.resources` rolls the PostgreSQL Pods. For a healthy
replicated Cluster, prefer `primaryUpdateMethod: switchover` for a sizing
change: CNPG updates the replicas first, then with the default `unsupervised`
strategy promotes an updated replica before replacing the former primary. The
`supervised` strategy waits for operator intervention. This still disconnects
clients; it is not a zero-downtime promise. A singleton has no replica to
promote and needs its own maintenance and recovery plan. See [CNPG rolling updates](https://cloudnative-pg.io/docs/current/rolling_update/).

1. Review the requested sizes against usage, startup and failover headroom, and
   capacity on the nodes where each instance can run. Confirm a recent usable
   backup, healthy continuous archiving, healthy instances, and a streaming
   replica caught up to a primary WAL position. Record the primary and Pod/PVC
   identities. Check the application-specific recovery path and agree on an
   acceptable interruption before proceeding.
2. Change the Cluster's request and update method through its Git owner. Apply
   one database at a time and observe each rollout before starting the next.
   When using `switchover`, do not change the PostgreSQL image and PostgreSQL
   configuration parameters in the same update; CNPG rejects that combination.
   Size Barman separately through its ObjectStore.
3. Measure service recovery through a representative client, including
   reconnection and the application's read/write path. Verify the new primary,
   read-write Service endpoint, expected replicas and streaming replication,
   PVC identities, archiving, and Flux reconciliation. Investigate failed
   application operations even if CNPG reports Ready.

On 2026-11-22, [Study Casino's sizing test](https://github.com/agentydragon/ducktape/pull/19119)
promoted its replica and restored two healthy instances. A one-second client
read probe saw an 11.1-second gap between successful reads and ten failed
attempts; it did not test committed writes. This is one observed rollout, not
an outage bound. The previous [four-database request wave](https://github.com/agentydragon/ducktape/pull/19102)
used `restart` and left three write endpoints unready for roughly three minutes
each while existing connections delayed shutdown. The [VPA report](https://agentydragon.github.io/ducktape/vpa/#rollout-status)
tracks the dated rollout evidence and remaining sizing work.

## Gotcha: replica stuck `0/1` after failover

A former primary can finish `pg_rewind`, enter standby and stay `0/1` for ~30 minutes while the
new primary is healthy: it needs WAL up to a minimum recovery ending LSN that the idle primary
has not sent (`airlock-db-1` needed `0/15000028`; the primary had sent and the replica replayed
`0/15000000`). `pg_switch_wal()` does not help while the primary idles at a WAL segment boundary;
one WAL record on the primary does: `select pg_create_restore_point('cnpg_recovery_nudge_<date>_<cluster>');`

## Current Compliance

No roster here — it drifts. The SSOT is the `Cluster` manifests themselves;
sweep them with:

```bash
rg -l '^kind: Cluster$' cluster/k8s cluster/generated -g '*.yaml'
```

Live instance counts and bound PVCs can differ from the declared configuration
during migrations; inspect both before changing storage.

Parked clusters (retained in Git; R2/R3 bind again on revival):

- `Props` (<../../props/deploy/>): suspended 2026-08-20 for a temporary teardown
  (<decisions.md> § "Parked application manifests").
- Proxmox-single: `firecrawl-db`, `inventree-db`, `tandoor-db` (`parked/{firecrawl,inventree,tandoor}/db`). Their
  manifests still name the retired `local-path` StorageClass — re-point to
  `piraeus-ssd-local` when reviving.
- `wayback-archive-db` (<../../x/loom/wayback/deploy/>): OVH-HA shape,
  retained in the parked Wayback package, outside the active Flux root.

The retired Haku dispatch database source has been removed. Its Flux owner remains
suspended with pruning disabled and `deletionPolicy: Orphan` while any retained CNPG
state receives a separate disposition review; this source cleanup does not delete live
database resources or PVCs.

## TODO

- [ ] Set up off-site backups for Proxmox-single clusters (see "CNPG Backup
      Strategy" in <plan.md>)
- [ ] Machine-check R1: pre-commit or CI check that no `image: postgres:*`
      appears in StatefulSets/Deployments outside of CNPG
- [ ] Machine-check R2: validate that every CNPG Cluster matches an allowed
      profile (instance count, region and storage class)
- [ ] Machine-check R3: validate that every CNPG Cluster uses the storage
      class R3 prescribes for its profile
- [ ] Machine-check R5: validate that app `nodeSelector` region matches its
      CNPG cluster's region
