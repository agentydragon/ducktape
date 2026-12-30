"""The SeaweedFS cluster on the OVH Kimsufi nodes: the `Seaweed` CR, its scheduled
maintenance scripts, the PodDisruptionBudgets the operator CRD has no
field for, and the `tenants` grant letting the `TENANTS` namespaces' S3 objects reference it.

Replication "001" (1 copy on a different node, same rack) survives a single node loss.
Volume server PVCs use Piraeus strict-local classes, one volume-topology group per node. S3 runs as a
standalone deployment (`spec.s3`, not `filer.s3`); the filer stays because S3 needs it for metadata.
Every component is pinned to OVH nodes: the operator default would let pods land anywhere.

The unit also carries the filer DB (`filer_db.py`), the s3 gateway's config Secret
(`s3_config.py`) and `stateful_infra`'s PriorityClass, whose charts `write_manifests` writes
into the same file as this one.

The filer config is kept in filer.toml so it can be syntax-checked independently. The
operator projects spec.filer.config into the ConfigMap mounted by the filer.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from constructs import Construct
from python.runfiles import Runfiles
from seaweed_adminscript_crds.com.seaweedfs.seaweed import (
    AdminScript,
    AdminScriptSpec,
    AdminScriptSpecClusterRef,
    AdminScriptSpecConcurrencyPolicy,
    AdminScriptSpecResources,
    AdminScriptSpecResourcesLimits,
    AdminScriptSpecResourcesRequests,
    AdminScriptSpecRestartPolicy,
)
from seaweed_resourcereferencegrant_crds.com.seaweedfs.seaweed import (
    ResourceReferenceGrant,
    ResourceReferenceGrantSpec,
    ResourceReferenceGrantSpecFrom,
    ResourceReferenceGrantSpecFromNamespaceSelector,
    ResourceReferenceGrantSpecFromNamespaceSelectorMatchExpressions,
    ResourceReferenceGrantSpecTo,
)
from seaweed_seaweed_crds.com.seaweedfs.seaweed import (
    Seaweed,
    SeaweedSpec,
    SeaweedSpecFiler,
    SeaweedSpecFilerAffinity,
    SeaweedSpecFilerAffinityNodeAffinity,
    SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecution,
    SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecutionPreference,
    SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecutionPreferenceMatchExpressions,
    SeaweedSpecFilerAffinityPodAntiAffinity,
    SeaweedSpecFilerAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution,
    SeaweedSpecFilerAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector,
    SeaweedSpecFilerEnv,
    SeaweedSpecFilerEnvValueFrom,
    SeaweedSpecFilerEnvValueFromSecretKeyRef,
    SeaweedSpecFilerLimits,
    SeaweedSpecFilerRequests,
    SeaweedSpecMaster,
    SeaweedSpecMasterAffinity,
    SeaweedSpecMasterAffinityPodAntiAffinity,
    SeaweedSpecMasterAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution,
    SeaweedSpecMasterAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector,
    SeaweedSpecMasterEnv,
    SeaweedSpecMasterLimits,
    SeaweedSpecMasterPersistence,
    SeaweedSpecMasterPersistenceResources,
    SeaweedSpecMasterPersistenceResourcesRequests,
    SeaweedSpecMasterRequests,
    SeaweedSpecMasterTolerations,
    SeaweedSpecS3,
    SeaweedSpecS3ConfigSecret,
    SeaweedSpecS3Env,
    SeaweedSpecS3Limits,
    SeaweedSpecS3Requests,
    SeaweedSpecS3Tolerations,
    SeaweedSpecVolumeTopology,
    SeaweedSpecVolumeTopologyAffinity,
    SeaweedSpecVolumeTopologyAffinityPodAntiAffinity,
    SeaweedSpecVolumeTopologyAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution,
    SeaweedSpecVolumeTopologyAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector,
    SeaweedSpecVolumeTopologyEnv,
    SeaweedSpecVolumeTopologyLimits,
    SeaweedSpecVolumeTopologyLivenessProbe,
    SeaweedSpecVolumeTopologyReadinessProbe,
    SeaweedSpecVolumeTopologyRequests,
    SeaweedSpecVolumeTopologyTolerations,
)

from cluster.cdk8s import node_scheduling, piraeus_storage, stateful_infra
from cluster.cdk8s.flux import write_kustomization
from cluster.cdk8s.generation import copy_source_file, write_charts
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.seaweedfs import filer_db, namespace, s3_config
from cluster.cdk8s.seaweedfs.endpoints import CLUSTER_NAME, FILER_LOG_PURGE, MASTER_METRICS_PORT, VOLUME_METRICS_PORT

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/seaweedfs/cluster"
# The operator's API group, which a ResourceReferenceGrant names on both sides.
GROUP = "seaweed.seaweedfs.com"
# Namespaces whose Buckets, S3Identities and S3Credentials may reference this cluster from
# outside its namespace; each comment names the module that builds them. The `tenants` grant
# admits exactly these.
TENANTS = {
    "atuin",  # atuin/server.py
    "authentik",  # authentik/db_backups.py
    "cdviz",  # cdviz/database.py
    "claude-session-sync",  # claude_session_sync.py
    "flux-system",  # seaweedfs/pr_visuals_bucket.py
    "gatus",  # gatus/app.py
    "gitlab",  # gitlab/dependencies.py
    "haku-console",  # haku/database.py
    "haku-mailbox",  # haku/mailbox/app.py
    "home-assistant",  # home_assistant/backup.py
    "langfuse",  # langfuse.py
    "litellm",  # litellm/database.py
    "llm-archive",  # langfuse_archive.py
    "loki",  # monitoring/loki.py
    "matrix",  # matrix/matrix.py
    "mcp-oauth-state",  # mcp_oauth_state.py
    "monitoring",  # monitoring/mimir.py, monitoring/tempo.py, monitoring/grafana_instance.py
    "nix-cache",  # nix_cache/attic.py
    "ntfy",  # ntfy.py
    "plaid-mcp",  # plaid_mcp/db.py
    "study-casino",  # study_casino/app.py
    "tofu-state",  # tofu_state.py
}
_HOSTNAME = "kubernetes.io/hostname"


def _component_labels(component: str) -> dict[str, str]:
    """The operator's pod labels for one component: the anti-affinity and the PDB select on them."""
    return {"app.kubernetes.io/component": component, "app.kubernetes.io/name": CLUSTER_NAME}


def _volume_topology(
    *,
    rack: str,
    storage: str,
    storage_class: str,
    disk: str,
    max_volume_counts: int,
    node_selector: dict[str, str],
    liveness_probe: SeaweedSpecVolumeTopologyLivenessProbe | None = None,
) -> SeaweedSpecVolumeTopology:
    return SeaweedSpecVolumeTopology(
        liveness_probe=liveness_probe,
        # Match the SeaweedFS 4.59 Helm chart's readiness interval. Operator 1.0.46
        # defaults to 90s, leaving SSD servers waiting over a minute after first heartbeat.
        readiness_probe=SeaweedSpecVolumeTopologyReadinessProbe(period_seconds=15),
        replicas=1,  # endpoints.volume_service_fqdn names this one server's Service.
        data_center="hil",
        rack=rack,
        priority_class_name=stateful_infra.NAME,
        # Soft heap ceiling at ~90% of the memory limit below, same pattern as the filer and
        # s3 gateway. Go's GC (GOGC=100) does not know the cgroup limit exists and lets the
        # heap overshoot before the next cycle, so a hard limit with no soft ceiling is a
        # kernel OOM-kill waiting for a busy enough moment -- which is what happened to
        # volume-hdd-0 (OOMKilled 3x, most recently 2026-08-17T22:02:46Z). volume-hdd-1 has
        # since reached 1345Mi against this 1536Mi limit (88%) over 30d. GOMEMLIMIT makes the
        # runtime trade CPU to stay under the cap instead of dying at it.
        env=[SeaweedSpecVolumeTopologyEnv(name="GOMEMLIMIT", value="1400MiB")],
        requests={
            "storage": SeaweedSpecVolumeTopologyRequests.from_string(storage),
            "cpu": SeaweedSpecVolumeTopologyRequests.from_string("100m"),
            "memory": SeaweedSpecVolumeTopologyRequests.from_string("512Mi"),
        },
        limits={"memory": SeaweedSpecVolumeTopologyLimits.from_string("1536Mi")},
        storage_class_name=storage_class,
        # MUST be the same in both groups. Even in topology-only mode the operator also
        # emits a topology-less `seaweedfs-volume-peer` Service (and a `seaweedfs-volume`
        # ServiceMonitor) whose selector matches EVERY volume pod but publishes a single
        # port. With ssd on 9328 that Service scraped the two ssd servers on 9325, which
        # they do not serve: two permanently-failing targets, enough to hold TargetDown
        # above its 10% threshold indefinitely. Nothing else needs these to differ -- 8444
        # and 18444 are already identical across both groups, and separate pods can share a
        # port number freely.
        metrics_port=VOLUME_METRICS_PORT,
        # Upload backpressure (2026-12-16, agentydragon/ducktape#25209).
        # Bulk registry copies put 4.8-15 GiB of uploads in flight on single HDD servers and
        # OOM-killed one at 08:37 that day. Over the prior 7 days the HDD servers' in-flight
        # p98 was <=36Mi and their working set p99 ~980Mi against GOMEMLIMIT 1400MiB, so
        # 256MB keeps 98%+ of samples unaffected and fits under the ~420Mi headroom. Over-limit
        # writes get a 503 after <=5s, which the filer retries on another volume.
        # Keep the default in-memory needle maps. On 2026-12-16, reopening 1,510 existing
        # LevelDB indexes on HDD 102453 took 6m38s to first heartbeat and 7m09s to Ready.
        # The shared HDD was 99.9% busy during the measured six minutes. The other servers
        # gained 116 volume IDs during the restart (agentydragon/ducktape#25207).
        # With in-memory maps, 102453 reached first heartbeat in 1m41s and Ready in 2m57s.
        # Mean container working sets (MiB) on HDDs 102453, 103656, 103711 respectively:
        # LevelDB 1,260 / 1,275 / 1,124 over 8 min before rollout, in-memory 517 / 332 / 274
        # over 5 min after rollout. Workloads differed, so these are whole-server observations,
        # not estimates of the memory occupied by the needle maps alone.
        # Compaction and replication/balance I/O caps: HDD p50 writes 6-8 MiB/s, p99 ~270 MiB/s
        # (read and write together, i.e. compaction/copy); 50 MB/s leaves most of the disk
        # to client traffic and still compacts a 16 GB volume in ~6 min.
        extra_args=[f"-disk={disk}", "-concurrentUploadLimitMB=256", "-compactionMBps=50", "-maintenanceMBps=50"],
        # Go read-only before the disk fills rather than trusting the slot cap -- the real
        # safety bound once maxVolumeCounts overcommits. On the ssd group NVMe#2 is one
        # shared XFS pool (this ssd server + forgejo-db + filer-db), so this also keeps a
        # reserve for the fragile CNPG DBs.
        min_free_space_percent=10,
        # Overcommit the volume-slot count: -max=0 auto-derives disk_size /
        # volumeSizeLimitMB slots and SeaweedFS pre-grabs ~2-6 (mostly-empty) volumes per
        # collection. Thin volumes make over-committing ~free; disk-full is bounded by
        # minFreeSpacePercent, not the slot cap.
        max_volume_counts=max_volume_counts,
        node_selector=node_selector,
        tolerations=[
            SeaweedSpecVolumeTopologyTolerations(
                key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
            )
        ],
        # Keep each volume server separate from every other Seaweed volume server on its node.
        affinity=SeaweedSpecVolumeTopologyAffinity(
            pod_anti_affinity=SeaweedSpecVolumeTopologyAffinityPodAntiAffinity(
                required_during_scheduling_ignored_during_execution=[
                    SeaweedSpecVolumeTopologyAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution(
                        label_selector=SeaweedSpecVolumeTopologyAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector(
                            match_labels={"app.kubernetes.io/instance": CLUSTER_NAME, **_component_labels("volume")}
                        ),
                        topology_key=_HOSTNAME,
                    )
                ]
            )
        ),
    )


# SSD and HDD tiering. volumeTopology is the
# sole volume-server source: the operator reconciles ONLY these groups
# (all-or-nothing -- it does NOT also honor a flat spec.volume, which we
# deliberately omit). Each group requires dataCenter + rack and is fully
# self-contained (no inheritance from a base spec.volume; topology-only deployment
# needs the operator's nil-safe BaseVolumeSpec fallback, added in 1.0.20).
VOLUME_TOPOLOGY: dict[str, SeaweedSpecVolumeTopology] = {
    # -disk=hdd matches the flat servers' default disk type ("" == hdd, verified
    # in seaweedfs 4.29 ToDiskType).
    #
    # The rack label is logical, not physical: OVH racks these boxes across THREE
    # racks (ovh_dedicated_server data source): 102453=H109A09,
    # 103656+103711=H109B04, and the ssd nodes 104952+104963=H108B01. This hdd
    # group carries ONE rack label (matching the flat servers, so volume.move
    # doesn't create transient same-rack placement mismatches). Deliberate: repl
    # 001 (same-rack, 2 nodes) needs >=2 nodes per rack, and a faithful per-rack
    # split would strand the singleton H109A09 (102453, the 3.6 TB disk) with no
    # bulk. Single-node tolerance is the accepted posture -- see
    # defaultReplication above.
    #
    # Slots are independent of bytes: tiny or partial collection volumes still
    # consume slots. 2000 leaves room for growth; minFreeSpacePercent remains the
    # physical-space guard.
    # The readiness label gates this PVC consumer until the HDD pool passes acceptance.
    "hdd-piraeus-103656": _volume_topology(
        rack="hil-ovh-h109b04",
        storage="1700Gi",
        storage_class=piraeus_storage.HDD_LOCAL,
        disk="hdd",
        max_volume_counts=2000,
        node_selector={
            **node_scheduling.HIL_OVH_NODE_SELECTOR,
            _HOSTNAME: "ovh-ns103656",
            "storage.allegedly.works/piraeus-ready": "true",
        },
    ),
    "hdd-piraeus-103711": _volume_topology(
        rack="hil-ovh-h109b04",
        storage="1700Gi",
        storage_class=piraeus_storage.HDD_LOCAL,
        disk="hdd",
        max_volume_counts=2000,
        node_selector={
            **node_scheduling.HIL_OVH_NODE_SELECTOR,
            _HOSTNAME: "ovh-ns103711",
            "storage.allegedly.works/piraeus-ready": "true",
        },
    ),
    "hdd-piraeus-102453": _volume_topology(
        rack="hil-ovh-h109b04",
        # TODO(agentydragon/ducktape#25364): Replace this delay when startup progress can
        # guide recovery. Under disk contention this server took 8m37s to become Ready
        # with in-memory maps, still loading volumes near the sixth liveness failure.
        liveness_probe=SeaweedSpecVolumeTopologyLivenessProbe(initial_delay_seconds=10 * 60),
        storage="2756Gi",  # This node has a larger HDD pool.
        storage_class=piraeus_storage.HDD_LOCAL,
        disk="hdd",
        max_volume_counts=2000,
        node_selector={
            **node_scheduling.HIL_OVH_NODE_SELECTOR,
            _HOSTNAME: "ovh-ns102453",
            "storage.allegedly.works/piraeus-ready": "true",
        },
    ),
    # The OVH NVMe groups hold the `ssd` disk type (-disk=ssd).
    # metricsPort also makes the operator create this group's ServiceMonitor.
    "ssd-piraeus": _volume_topology(
        rack="hil-ovh-h108b01",
        storage="250Gi",
        storage_class=piraeus_storage.SSD_LOCAL,
        disk="ssd",
        max_volume_counts=200,
        node_selector={_HOSTNAME: "ovh-ns1001419"},
    ),
    "ssd-piraeus-104952": _volume_topology(
        rack="hil-ovh-h108b01",
        storage="250Gi",
        storage_class=piraeus_storage.SSD_LOCAL,
        disk="ssd",
        max_volume_counts=200,
        node_selector={_HOSTNAME: "ovh-ns104952", "storage.allegedly.works/piraeus-ready": "true"},
    ),
    "ssd-piraeus-104963": _volume_topology(
        rack="hil-ovh-h108b01",
        storage="250Gi",
        storage_class=piraeus_storage.SSD_LOCAL,
        disk="ssd",
        max_volume_counts=200,
        node_selector={_HOSTNAME: "ovh-ns104963", "storage.allegedly.works/piraeus-ready": "true"},
    ),
}


def _filer_db_env(name: str, key: str) -> SeaweedSpecFilerEnv:
    return SeaweedSpecFilerEnv(
        name=name,
        value_from=SeaweedSpecFilerEnvValueFrom(
            secret_key_ref=SeaweedSpecFilerEnvValueFromSecretKeyRef(name=filer_db.POSTGRES.app_secret.name, key=key)
        ),
    )


def seaweed(scope: Construct) -> Seaweed:
    return Seaweed(
        scope,
        "seaweed",
        metadata=ApiObjectMetadata(name=CLUSTER_NAME, namespace=namespace.NAME),
        spec=SeaweedSpec(
            # 4.x is required for the Bucket CR's access wiring: the filer's gRPC server
            # unconditionally registers `iam_pb.SeaweedIdentityAccessManagement` starting at
            # commit f41925b60 ("Embed IAM API into S3 server", in 4.03). Before that, the
            # operator's BucketAdmin couldn't call the IAM gRPC service (Unimplemented), so
            # every Bucket CR landed Failed regardless of whether the bucket was fresh or
            # pre-existing. The seaweedfs-operator 1.0.19 image imports SeaweedFS at commit
            # a1e5eb9da (between 4.23 and 4.24), so 4.44 remains compatible with the
            # operator's expected wire surface.
            #
            # Upgrade safety: changelog scan from 3.93 to 4.44 found no on-disk format
            # changes (leveldb2 filer store, volume .dat/.idx, s3-config.json all stable), no
            # breaking gRPC changes (only additions to filer_pb / master_pb / iam_pb), and
            # split-brain prevention via persistent ClusterID is single-master-friendly
            # (auto-generates on first start).
            image="chrislusf/seaweedfs:4.59",
            volume_server_disk_count=1,
            master=SeaweedSpecMaster(
                # 3-instance raft, spread across kimsufi hosts. Quorum 2/3 -> cluster survives
                # any single-node outage. Tolerate the CP taint matching volume + s3.
                replicas=3,
                # Raft log, snapshots, term/vote and TopologyId must survive Pod replacement.
                # Existing masters were migrated in October 2026; historical note:
                # cluster/docs/lessons_learned/2026_10_19_seaweedfs_master_persistence.md.
                persistence=SeaweedSpecMasterPersistence(
                    enabled=True,
                    storage_class_name=piraeus_storage.SSD_LOCAL,
                    mount_path="/data",
                    resources=SeaweedSpecMasterPersistenceResources(
                        requests={"storage": SeaweedSpecMasterPersistenceResourcesRequests.from_string("4Gi")}
                    ),
                ),
                # SeaweedFS derives each volume server's maximum logical volume count from disk
                # size / volumeSizeLimitMB. 30GB left the first two 1.8TiB servers at 61/61
                # logical volumes after only a handful of collections, so new replicated
                # collections could not grow. 16GB keeps object chunks well below the
                # per-volume cap while leaving enough free slots for new collections.
                volume_size_limit_mb=16000,
                # Accepted posture (operator decision 2026-09-02): single-NODE failure
                # tolerance. 001 = one extra copy on another volume server in the same rack;
                # all three HDD servers carry one rack label, so a rack-level failure at OVH
                # (they are physically in two racks) can take both copies. Rack-fault
                # tolerance would need the HDD group split per physical rack plus repl 010,
                # which strands the singleton H109A09 box with no bulk; whether OVH can supply
                # a node in the other rack is unknown. Not planned; revisit only if a fourth
                # HDD node lands.
                default_replication="001",
                # A server disconnect can leave a bucket without a writable pair. Growing by
                # six then leaves mostly empty volumes when the server returns. Default to one
                # new logical volume per growth request, still with two copies.
                # https://github.com/agentydragon/ducktape/issues/25207
                env=[SeaweedSpecMasterEnv(name="WEED_MASTER_VOLUME_GROWTH_COPY_2", value="1")],
                metrics_port=MASTER_METRICS_PORT,
                # QoS / eviction protection (see cluster/docs/lessons_learned/
                # 2026_06_19_seaweedfs_descheduler_dns_race_crashloop.md). Without requests
                # these pods are BestEffort: the descheduler's first eviction target (QoS
                # tiebreak) and the kernel OOM-killer's first victim under node memory
                # pressure. Requests sized above steady-state (raft metadata is light, ~40Mi
                # observed) so usage normally sits at/below request -> kubelet ranks them last
                # for node-pressure eviction. Memory limit is a generous safety cap; no CPU
                # limit (avoid throttling raft). priorityClassName defers them in the
                # descheduler's primary (priority) sort and shields from preemption.
                priority_class_name=stateful_infra.NAME,
                requests={
                    "cpu": SeaweedSpecMasterRequests.from_string("50m"),
                    "memory": SeaweedSpecMasterRequests.from_string("128Mi"),
                },
                limits={"memory": SeaweedSpecMasterLimits.from_string("512Mi")},
                node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                tolerations=[
                    SeaweedSpecMasterTolerations(
                        key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
                    )
                ],
                # Hard anti-affinity -- each master on a different host so raft quorum can
                # actually survive a node loss.
                affinity=SeaweedSpecMasterAffinity(
                    pod_anti_affinity=SeaweedSpecMasterAffinityPodAntiAffinity(
                        required_during_scheduling_ignored_during_execution=[
                            SeaweedSpecMasterAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution(
                                label_selector=SeaweedSpecMasterAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector(
                                    match_labels=_component_labels("master")
                                ),
                                topology_key=_HOSTNAME,
                            )
                        ]
                    )
                ),
            ),
            volume_topology=VOLUME_TOPOLOGY,
            filer=SeaweedSpecFiler(
                # 2-replica HA. The filer is a stateless metadata gateway to the shared
                # postgres2 store (seaweedfs-filer-db-ssd), so both replicas serve identical
                # data and concurrent writes are handled by enableUpsert. HA lets the filer
                # roll / drain without a SeaweedFS-wide metadata stall, and (with the
                # affinity below) keeps it off control-plane system disks.
                # NOTE: the metadata DB still has no off-cluster WAL/PITR backup -- only the
                # 2-instance CNPG streaming replication. That gap is independent of the filer
                # replica count but worth closing (it is the SSOT for all SeaweedFS data; see
                # the 2026_05_27 filer-metadata-loss lesson).
                replicas=2,
                config=(Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/seaweedfs/filer.toml").read_text(),
                env=[
                    # Soft heap ceiling ~90% of the memory limit below; see the sizing note at
                    # requests/limits. Go's GC (GOGC=100) otherwise ignores the cgroup limit
                    # and overshoots -> kernel OOM-kill.
                    SeaweedSpecFilerEnv(name="GOMEMLIMIT", value="700MiB"),
                    # Postgres credentials override filer.toml [postgres2] keys via viper's
                    # env-var binding (WEED_<key>, dot->underscore); CNPG syncs the Secret onto
                    # the DB's seaweedfs role.
                    _filer_db_env("WEED_POSTGRES2_USERNAME", "username"),
                    _filer_db_env("WEED_POSTGRES2_PASSWORD", "password"),
                ],
                metrics_port=9326,
                # QoS / eviction protection as on master. With 2 replicas, a minAvailable:1
                # PDB keeps the descheduler / node drains from taking both filers down at
                # once.
                #
                # Memory sizing: the filer is a metadata gateway to Postgres (postgres2
                # backend -- metadata lives in the DB, not in-pod), so steady-state is modest
                # (~190Mi peak / ~136Mi current in our Mimir history). BUT the filer idle floor
                # jumped in SeaweedFS 4.18+: per upstream
                # https://github.com/seaweedfs/seaweedfs/issues/9035 the filer now uses
                # 250-360Mi idle (vs 80-90Mi in 4.17), and that issue's reporter OOM-loops a
                # 256Mi-limited filer every 3-5min. Sized on data, same pattern as the s3
                # gateway below:
                #   - request 384Mi: above the 360Mi reported idle ceiling, so kubelet
                #     node-pressure eviction ranks it last.
                #   - limit 768Mi: ~2x the reported idle ceiling, ~4x our observed peak.
                #   - GOMEMLIMIT=700MiB (set in env above): soft ceiling so Go GCs harder
                #     instead of being OOM-killed at the cap.
                priority_class_name=stateful_infra.NAME,
                requests={
                    "cpu": SeaweedSpecFilerRequests.from_string("50m"),
                    "memory": SeaweedSpecFilerRequests.from_string("384Mi"),
                },
                limits={"memory": SeaweedSpecFilerLimits.from_string("768Mi")},
                node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                affinity=SeaweedSpecFilerAffinity(
                    # Hard anti-affinity -- one filer per host, so the 2 replicas never share a
                    # node and a single node loss can't take out both.
                    pod_anti_affinity=SeaweedSpecFilerAffinityPodAntiAffinity(
                        required_during_scheduling_ignored_during_execution=[
                            SeaweedSpecFilerAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecution(
                                label_selector=SeaweedSpecFilerAffinityPodAntiAffinityRequiredDuringSchedulingIgnoredDuringExecutionLabelSelector(
                                    match_labels=_component_labels("filer")
                                ),
                                topology_key=_HOSTNAME,
                            )
                        ]
                    ),
                    # Prefer ordinary workers; this soft rule only affects filer CP fallback.
                    node_affinity=SeaweedSpecFilerAffinityNodeAffinity(
                        preferred_during_scheduling_ignored_during_execution=[
                            SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecution(
                                weight=100,
                                preference=SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecutionPreference(
                                    match_expressions=[
                                        SeaweedSpecFilerAffinityNodeAffinityPreferredDuringSchedulingIgnoredDuringExecutionPreferenceMatchExpressions(
                                            key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="DoesNotExist"
                                        )
                                    ]
                                ),
                            )
                        ]
                    ),
                ),
            ),
            s3=SeaweedSpecS3(
                replicas=2,  # stateless S3 gateway -- scales freely across the 3 kimsufi hosts
                config_secret=SeaweedSpecS3ConfigSecret(name=s3_config.SECRET_NAME, key=s3_config.SECRET_KEY),
                # `weed s3` only reads seaweedfs-s3-config at startup, so it must roll when ESO
                # reassembles that Secret (tenant added/rotated): Reloader's `autoReloadAll` rolls
                # it. No `reloader.stakater.com/auto` here: `spec.s3.annotations` lands on the pod
                # template, and Reloader reads only the Deployment's own metadata.
                metrics_port=9327,
                # QoS / eviction protection (the PDB is `_pod_disruption_budget(chart, "s3", ...)`).
                #
                # Memory is load-driven, NOT a fixed footprint: it tracks concurrent in-flight
                # transfers (our load is dominated by Mimir TSDB block range-GETs -- verified
                # via SeaweedFS_s3_request_total) plus the in-process Iceberg REST catalog. The
                # in-memory chunk cache (-cacheCapacityMB) is off (default 0), so there is
                # nothing to cap there. The upstream Helm chart's 128Mi/512Mi is sized for a
                # *lightweight* gateway; ours is not. Mimir query/compaction bursts drove the
                # pre-limit pods to ~1.7Gi peak (observed in our own Mimir history), so a 512Mi
                # limit hard-OOM-looped the pod every ~10min (exit 137). Sizing, on data:
                #   - request 512Mi: above steady-state (~400Mi) so kubelet node-pressure
                #     eviction ranks it last (same logic as the volume servers above).
                #   - limit 2Gi: comfortably above the observed ~1.7Gi burst peak.
                #   - GOMEMLIMIT=1800MiB: soft ceiling ~90% of the limit. Go's GC otherwise
                #     ignores the cgroup limit (GOGC=100 lets the heap overshoot before the
                #     next GC -> kernel OOM-kill). This makes the runtime trade CPU to stay
                #     under the cap instead of dying -- the "avoid container-OOM-on-own-limit"
                #     caveat from the 2026_06_19 descheduler RCA, done properly for s3.
                priority_class_name=stateful_infra.NAME,
                env=[SeaweedSpecS3Env(name="GOMEMLIMIT", value="1800MiB")],
                requests={
                    "cpu": SeaweedSpecS3Requests.from_string("50m"),
                    "memory": SeaweedSpecS3Requests.from_string("512Mi"),
                },
                limits={"memory": SeaweedSpecS3Limits.from_string("2Gi")},
                # weed s3 defaults -ip.bind to localhost -- kubelet's readiness probe from
                # outside the pod gets "connection refused". Bind to 0.0.0.0 so probes (and
                # the Service ClusterIP) reach the API.
                # -concurrentUploadLimitMB (2026-12-16, agentydragon/ducktape#25209): bounds request
                # bodies held for upload; over-limit uploads wait, then get S3 SlowDown, which AWS
                # SDK clients retry with backoff. 7-day working set p99 ~1070Mi against
                # GOMEMLIMIT 1800MiB leaves ~730Mi; 512MB fits with margin. (The gateway's
                # in-flight upload metrics read 0 until a limit is set, so they gave no baseline.)
                # Server-side copies (UploadPartCopy) carry no body and are not bounded by this.
                extra_args=["-ip.bind=0.0.0.0", "-concurrentUploadLimitMB=512"],
                node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                # Allow kimsufi CPs as scheduling targets so s3 can spread across OVH hosts
                # when desirable. Stateless gateway -- no I/O contention.
                tolerations=[
                    SeaweedSpecS3Tolerations(
                        key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
                    )
                ],
            ),
        ),
    )


def _pod_disruption_budget(scope: Construct, component: str, *, min_available: int) -> None:
    k8s.KubePodDisruptionBudget(
        scope,
        f"pdb-{component}",
        metadata=k8s.ObjectMeta(name=component, namespace=namespace.NAME),
        spec=k8s.PodDisruptionBudgetSpec(
            min_available=k8s.IntOrString.from_number(min_available),
            selector=k8s.LabelSelector(match_labels=_component_labels(component)),
        ),
    )


def _tenants_grant(scope: Construct) -> None:
    """One `from` entry per kind, selecting the tenants by namespace name: the CRD caps `from`
    at 16 entries, fewer than one per kind and tenant."""
    tenants = ResourceReferenceGrantSpecFromNamespaceSelector(
        match_expressions=[
            ResourceReferenceGrantSpecFromNamespaceSelectorMatchExpressions(
                key="kubernetes.io/metadata.name", operator="In", values=sorted(TENANTS)
            )
        ]
    )
    ResourceReferenceGrant(
        scope,
        "tenants",
        metadata=ApiObjectMetadata(
            name="tenants",
            namespace=namespace.NAME,
            annotations={
                "description": "Lets the tenant namespaces' Buckets, S3Identities and S3Credentials reference this cluster."
            },
        ),
        spec=ResourceReferenceGrantSpec(
            from_=[
                ResourceReferenceGrantSpecFrom(group=GROUP, kind=kind, namespace_selector=tenants)
                for kind in ("Bucket", "S3Identity", "S3Credentials")
            ],
            to=[ResourceReferenceGrantSpecTo(group=GROUP, kind="Seaweed", name=CLUSTER_NAME)],
        ),
    )


def _maintenance_script(
    chart: Chart, name: str, *, schedule: str, description: str, script: str, suspend: bool
) -> None:
    AdminScript(
        chart,
        name,
        metadata=ApiObjectMetadata(name=name, namespace=namespace.NAME, annotations={"description": description}),
        spec=AdminScriptSpec(
            cluster_ref=AdminScriptSpecClusterRef(name=CLUSTER_NAME),
            schedule=schedule,
            time_zone="Etc/UTC",
            suspend=suspend,
            concurrency_policy=AdminScriptSpecConcurrencyPolicy.FORBID,
            restart_policy=AdminScriptSpecRestartPolicy.NEVER,
            backoff_limit=0,
            starting_deadline_seconds=300,
            active_deadline_seconds=21600,
            successful_jobs_history_limit=1,
            failed_jobs_history_limit=3,
            resources=AdminScriptSpecResources(
                requests={
                    "cpu": AdminScriptSpecResourcesRequests.from_string("100m"),
                    "memory": AdminScriptSpecResourcesRequests.from_string("128Mi"),
                },
                limits={"memory": AdminScriptSpecResourcesLimits.from_string("512Mi")},
            ),
            script=script,
        ),
    )


def chart(app: App) -> Chart:
    chart = Chart(app, CLUSTER_NAME, disable_resource_name_hashes=True)
    seaweed(chart)
    _maintenance_script(
        chart,
        "replication-repair",
        schedule="17 * * * *",
        suspend=False,
        description="Hourly copy-only repair of SeaweedFS volume replica placement, then disk-usage balance.",
        # Keep the boolean value attached: `-doDelete false` parses as true. The CLI
        # otherwise also deletes excess/misplaced replicas. Pruning after a node returns
        # remains a deliberate operator action.
        script=(
            "lock\n"
            "volume.fix.replication -apply -doDelete=false -maxParallelization=2"
            " -maxParallelizationPerServer=1 -retry=5\n"
            # Slot counts are deliberately overcommitted (maxVolumeCounts above), so the
            # default slot-density balance can't see bytes. -byDiskUsage ranks servers by
            # their reported filesystem use, and the default -maxDiskUsagePercent=90 skips
            # full targets. That filesystem is the volume PVC, not the Piraeus thin pool.
            "volume.balance -collection ALL_COLLECTIONS -byDiskUsage -apply -maxParallelization 1\n"
            "unlock\n"
        ),
    )
    # fs.log.purge selects whole UTC day directories by mtime. The operator runs
    # weed shell against this cluster and the command discovers all its filers.
    _maintenance_script(
        chart,
        FILER_LOG_PURGE,
        schedule="47 4 * * *",
        suspend=False,
        description="Expire filer metadata change logs older than 30 days.",
        script="fs.log.purge -daysAgo=30 -v\n",
    )
    # The descheduler honors PDBs unconditionally, so these are the lever that stops it (and
    # `kubectl drain` / node-autoscaler) from breaking quorum via voluntary eviction -- the
    # trigger behind the 2026-06-19 crash-loop incident (cluster/docs/lessons_learned/
    # 2026_06_19_seaweedfs_descheduler_dns_race_crashloop.md). minAvailable 2 of 3 on
    # master/volume preserves raft quorum and >=2 replicas (replication 001); 1 of the 2
    # filers keeps a drain from causing a SeaweedFS-wide metadata stall; 1 of the 2 stateless
    # s3 gateways keeps S3 serving through a drain.
    _pod_disruption_budget(chart, "master", min_available=2)
    _pod_disruption_budget(chart, "volume", min_available=2)
    _pod_disruption_budget(chart, "filer", min_available=1)
    _pod_disruption_budget(chart, "s3", min_available=1)
    _tenants_grant(chart)
    return chart


def write_manifests(root: Path) -> None:
    write_kustomization(
        root / OUTPUT_DIR,
        resources=[
            write_charts(root, OUTPUT_DIR, chart, s3_config.chart, filer_db.chart, stateful_infra.priority_class_chart),
            copy_source_file(root, OUTPUT_DIR, "cluster/cdk8s/seaweedfs/seaweedfs-filer-db-ssd-creds.sops.yaml"),
            # Contains only the SOPS Secret: the admin's S3 credentials. Tenants' S3Identity and
            # S3Credentials objects live with their Bucket.
            copy_source_file(root, OUTPUT_DIR, "cluster/cdk8s/seaweedfs/identities/admin.sops.yaml"),
        ],
    )
