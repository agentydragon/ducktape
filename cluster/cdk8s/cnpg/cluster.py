"""CNPG Cluster and Database declarations, placement, and client references."""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import Cpu, Role, RoleBinding, RolePolicyRule, ServiceAccount
from cnpg_cluster_crds.io.cnpg.postgresql import (
    Cluster,
    ClusterSpec,
    ClusterSpecAffinity,
    ClusterSpecAffinityTolerations,
    ClusterSpecBootstrap,
    ClusterSpecBootstrapInitdb,
    ClusterSpecBootstrapInitdbSecret,
    ClusterSpecCertificates,
    ClusterSpecImagePullSecrets,
    ClusterSpecManaged,
    ClusterSpecMonitoring,
    ClusterSpecMonitoringCustomQueriesConfigMap,
    ClusterSpecPlugins,
    ClusterSpecPostgresql,
    ClusterSpecPrimaryUpdateMethod,
    ClusterSpecProbes,
    ClusterSpecProbesLiveness,
    ClusterSpecProbesLivenessIsolationCheck,
    ClusterSpecResources,
    ClusterSpecResourcesRequests,
    ClusterSpecStorage,
)
from cnpg_database_crds.io.cnpg.postgresql import (
    Database as _Database,
    DatabaseSpec,
    DatabaseSpecCluster,
    DatabaseSpecDatabaseReclaimPolicy,
    DatabaseSpecExtensions,
)
from constructs import Construct

from cluster.cdk8s import goldilocks, node_scheduling, piraeus_storage
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.namespaces import VPA_UPDATE_MODE_LABEL, Vpa
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

POSTGRES_IMAGE = "ghcr.io/cloudnative-pg/postgresql:18.1-system-trixie"
# CLEANUP(added 2027-01-02): Move POSTGRES_IMAGE to this release and delete this constant once the databases
#   that set it have run healthily on it.
NEXT_POSTGRES_IMAGE = "ghcr.io/cloudnative-pg/postgresql:18.7-system-trixie"
# The CNPG-I plugin that archives a Cluster's WAL and takes its base backups into an ObjectStore.
BARMAN_PLUGIN = "barman-cloud.cloudnative-pg.io"
# The port of every Service CNPG creates for a Cluster.
PORT = Port(name="postgres", number=5432)
_CONTROL_PLANE_TOLERATION = ClusterSpecAffinityTolerations(
    key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
)
_OVH_CONTROL_PLANE_AFFINITY = ClusterSpecAffinity(
    node_selector=node_scheduling.HIL_OVH.node_selector,
    tolerations=[_CONTROL_PLANE_TOLERATION],
    topology_key="kubernetes.io/hostname",
    pod_anti_affinity_type="required",
)


@dataclass(frozen=True)
class ClusterPlacement:
    """The explicit CNPG affinity and storage class, including node-role eligibility."""

    storage_class: str
    affinity: ClusterSpecAffinity | None


# OVH Piraeus SSD pools are on control-plane nodes, so this profile carries their toleration.
OVH_PIRAEUS_SSD = ClusterPlacement(storage_class=piraeus_storage.SSD_LOCAL, affinity=_OVH_CONTROL_PLANE_AFFINITY)
OVH_PIRAEUS_HDD = ClusterPlacement(storage_class=piraeus_storage.HDD_LOCAL, affinity=_OVH_CONTROL_PLANE_AFFINITY)
# Single-instance only: one node, so no anti-affinity to satisfy.
OPTIPLEX_PIRAEUS_SSD = ClusterPlacement(
    storage_class=piraeus_storage.SSD_LOCAL,
    affinity=ClusterSpecAffinity(node_selector=node_scheduling.OPTIPLEX.node_selector),
)


@dataclass(frozen=True)
class PostgresRef:
    """A CNPG Cluster as clients address it: CNPG names the primary's Service `<name>-rw` and labels
    every instance Pod `cnpg.io/cluster: <name>`. `app_secret` holds the credentials of the owner
    role `bootstrap.initdb` names."""

    name: str
    namespace: str
    app_secret: SecretRef

    @classmethod
    def generated(cls, *, name: str, namespace: str) -> PostgresRef:
        """A Cluster whose owner credentials CNPG generates into `<name>-app`."""
        return cls(name=name, namespace=namespace, app_secret=SecretRef(namespace=namespace, name=f"{name}-app"))

    @property
    def rw(self) -> ServiceRef:
        """The primary's Service."""
        return ServiceRef(
            name=f"{self.name}-rw",
            port=PORT,
            pods=Pods(namespace=self.namespace, labels=(("cnpg.io/cluster", self.name),)),
        )

    @property
    def ro(self) -> ServiceRef:
        """CNPG's replica-only Service, which has no endpoints without a ready standby."""
        return ServiceRef(
            name=f"{self.name}-ro",
            port=PORT,
            pods=Pods(
                namespace=self.namespace, labels=(("cnpg.io/cluster", self.name), ("cnpg.io/instanceRole", "replica"))
            ),
        )


def same_owner_initdb(
    name: str, *, secret: SecretRef | None = None, locale_c_type: str | None = None, locale_collate: str | None = None
) -> ClusterSpecBootstrapInitdb:
    """`ClusterSpecBootstrapInitdb` for the common case where the app's database and its
    owning role both take the app's own name. `secret` holds the owner's credentials where they
    are not the `<cluster>-app` Secret CNPG generates."""
    return ClusterSpecBootstrapInitdb(
        database=name,
        owner=name,
        secret=None if secret is None else ClusterSpecBootstrapInitdbSecret(name=secret.name),
        locale_c_type=locale_c_type,
        locale_collate=locale_collate,
    )


def resource_requests(*, cpu_millis: int, memory_mib: int) -> ClusterSpecResources:
    """Scheduling requests for the postgres and bootstrap-controller containers."""
    return ClusterSpecResources(
        requests={
            "cpu": ClusterSpecResourcesRequests.from_string(Cpu.millis(cpu_millis).amount),
            "memory": ClusterSpecResourcesRequests.from_string(Size.mebibytes(memory_mib).as_string()),
        }
    )


def cluster(
    scope: Construct,
    id: str,
    *,
    ref: PostgresRef,
    profile: ClusterPlacement,
    size: str,
    initdb: ClusterSpecBootstrapInitdb | None,
    wal_archive: bool,
    resize_in_use_volumes: bool | None = None,
    instances: int = 2,
    image_name: str | None = POSTGRES_IMAGE,
    image_pull_secrets: Sequence[ClusterSpecImagePullSecrets] | None = None,
    annotations: dict[str, str] | None = None,
    managed: ClusterSpecManaged | None = None,
    certificates: ClusterSpecCertificates | None = None,
    postgresql: ClusterSpecPostgresql | None = None,
    resources: ClusterSpecResources | None = None,
    primary_update_method: ClusterSpecPrimaryUpdateMethod | None = None,
    custom_queries_config_map: Sequence[ClusterSpecMonitoringCustomQueriesConfigMap] | None = None,
) -> Cluster:
    """`ref`'s CNPG `Cluster`. Keywords are `ClusterSpec` fields under the same names and types,
    except `initdb` (`bootstrap.initdb`; `None` leaves CNPG's default, an `app` database and
    owner), `profile` (the explicit affinity and storage class, including node-role tolerations),
    `size`/`resize_in_use_volumes` (`storage`; `None` leaves CNPG's default, while
    `False` prevents resizing existing PVCs when the template size changes; new claims still use
    `size`), and `wal_archive`, which makes the barman-cloud plugin archive WAL to the ObjectStore named
    `ref.name` (`backup.CnpgBackup` builds it). Our policy: 2 instances
    (cluster/docs/cnpg_conventions.md R2) on `POSTGRES_IMAGE`; `image_name=None` runs the
    operator's default image. Every Cluster disables the liveness isolation check -- CNPG 1.27+
    otherwise kills a primary it considers isolated on a transient network blip -- and enables
    the PodMonitor.
    """
    return Cluster(
        scope,
        id,
        metadata=ApiObjectMetadata(
            name=ref.name,
            namespace=ref.namespace,
            # CNPG owns instance sizing and rollouts (R7), even in Auto or Initial namespaces.
            annotations={**(annotations or {}), VPA_UPDATE_MODE_LABEL: Vpa.RECOMMEND},
        ),
        spec=ClusterSpec(
            storage=ClusterSpecStorage(
                storage_class=profile.storage_class, size=size, resize_in_use_volumes=resize_in_use_volumes
            ),
            instances=instances,
            image_name=image_name,
            image_pull_secrets=image_pull_secrets,
            bootstrap=None if initdb is None else ClusterSpecBootstrap(initdb=initdb),
            affinity=profile.affinity,
            managed=managed,
            certificates=certificates,
            postgresql=postgresql,
            plugins=(
                [
                    ClusterSpecPlugins(
                        name=BARMAN_PLUGIN, is_wal_archiver=True, parameters={"barmanObjectName": ref.name}
                    )
                ]
                if wal_archive
                else None
            ),
            resources=resources,
            primary_update_method=primary_update_method,
            probes=ClusterSpecProbes(
                liveness=ClusterSpecProbesLiveness(
                    isolation_check=ClusterSpecProbesLivenessIsolationCheck(enabled=False)
                )
            ),
            # TODO: Migrate to manually managed PodMonitors (enablePodMonitor is deprecated).
            monitoring=ClusterSpecMonitoring(
                enable_pod_monitor=True, custom_queries_config_map=custom_queries_config_map
            ),
        ),
    )


def goldilocks_cnpg_access(scope: Construct, *, namespace: str) -> None:
    """Allow Goldilocks to list CNPG Clusters once per managed namespace."""
    # Goldilocks follows instance Pod owner references by listing all Clusters in the
    # namespace. Every Cluster must override the namespace update mode first (R7).
    metadata = ApiObjectMetadata(name=f"{goldilocks.NAME}-cnpg", namespace=namespace)
    role = Role(
        scope,
        "goldilocks-cnpg-role",
        metadata=metadata,
        rules=[RolePolicyRule(verbs=["list"], resources=[custom_resource("postgresql.cnpg.io", "clusters")])],
    )
    RoleBinding(scope, "goldilocks-cnpg-binding", metadata=metadata, role=role).add_subjects(
        ServiceAccount.from_service_account_name(
            scope, "goldilocks-controller", f"{goldilocks.NAME}-controller", namespace_name=goldilocks.NAMESPACE
        )
    )


class Database(_Database):
    """Our policy: keep the PostgreSQL database when its Kubernetes object is pruned."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        *,
        metadata: ApiObjectMetadata,
        cluster: Cluster,
        name: str,
        owner: str,
        database_reclaim_policy: DatabaseSpecDatabaseReclaimPolicy | None = DatabaseSpecDatabaseReclaimPolicy.RETAIN,
        extensions: Sequence[DatabaseSpecExtensions] | None = None,
    ) -> None:
        if metadata.namespace != cluster.metadata.namespace:
            raise ValueError("A CNPG Database and its Cluster must be in the same namespace")
        super().__init__(
            scope,
            id,
            metadata=metadata,
            spec=DatabaseSpec(
                cluster=DatabaseSpecCluster(name=cluster.name),
                name=name,
                owner=owner,
                database_reclaim_policy=database_reclaim_policy,
                extensions=extensions,
            ),
        )
