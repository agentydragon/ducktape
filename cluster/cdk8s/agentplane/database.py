"""The shared CNPG Postgres Cluster, per-service Databases, and ESO-generated
credentials for managed roles.
"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from typing import Literal

import yaml
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from cilium_crds.io.cilium import CiliumNetworkPolicySpecEgress
from cnpg_cluster_crds.io.cnpg.postgresql import (
    ClusterSpecImagePullSecrets,
    ClusterSpecManaged,
    ClusterSpecManagedRoles,
    ClusterSpecManagedRolesEnsure,
    ClusterSpecManagedRolesPasswordSecret,
    ClusterSpecMonitoringCustomQueriesConfigMap,
    ClusterSpecPostgresql,
    ClusterSpecPrimaryUpdateMethod,
    ClusterSpecResources,
)
from cnpg_database_crds.io.cnpg.postgresql import (
    DatabaseSpecDatabaseReclaimPolicy,
    DatabaseSpecEnsure,
    DatabaseSpecExtensions,
    DatabaseSpecExtensionsEnsure,
)
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from python.runfiles import Runfiles

from agentplane.postgres.background import runner_pb2
from cluster.cdk8s.agentplane import pg_squeeze
from cluster.cdk8s.agentplane.database_reader import grant_job, grant_network_policy
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_database import READER_ROLE, SHADOW_ROLE, Database, role_secret_name
from cluster.cdk8s.cnpg import cluster as cnpg  # Local `cluster` parameters shadow the module name.
from cluster.cdk8s.cnpg.cluster import ClusterPlacement
from cluster.cdk8s.cnpg.role_credentials import mint_db_role_secret
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation

_ELECTRIC_ROLE = "electric"
_HTTP_BODY_MONITOR_ROLE = "http_body_monitor"
_SAMPLER_WAL_METRICS_CONFIG_MAP = "postgres-sampler-wal-queries"
# PostgreSQL invalidates a replication slot that retains more WAL than this.
MAX_SLOT_WAL_KEEP_BYTES = 16 << 30


def background_migrations() -> runner_pb2.Runner:
    """Background migration limits for a service whose database is on this Cluster."""
    return runner_pb2.Runner(
        lease=Duration(seconds=60),
        lock_timeout=Duration(seconds=1),
        batch_delay=Duration(nanos=500_000_000),
        pass_delay=Duration(seconds=60),
        poll=Duration(seconds=30),
        # Well under the slot limit, so a lagging slot keeps room to catch up after a pause, and at most
        # 1 GiB, above Electric's usual lag of up to a few hundred MB.
        max_retained_wal_bytes=min(MAX_SLOT_WAL_KEEP_BYTES // 2, 1 << 30),
        status_interval=Duration(seconds=5),
    )


def postgres(env: Environment) -> cnpg.PostgresRef:
    """The environment's shared Cluster."""
    return cnpg.PostgresRef.generated(name="postgres", namespace=env.namespace)


def egress(env: Environment) -> CiliumNetworkPolicySpecEgress:
    """A client's rule reaching the environment's shared Cluster."""
    return postgres(env).rw.k8s_egress()


def _role_credentials(
    scope: Construct, id: str, *, cluster: cnpg.PostgresRef, role: str, database_name: str | None = None
) -> None:
    """The ESO Password generator + ExternalSecret pair minting one managed role's
    login credentials, in the shape the Cluster's `managed.roles[].passwordSecret` and
    the role's own consumers expect.
    """
    mint_db_role_secret(
        scope,
        id,
        name=role_secret_name(role),
        cluster=cluster,
        role=role,
        database=database_name or role,
        url_key="uri",
    )


@dataclass(frozen=True)
class DbProps:
    instances: int
    # Archive WAL to the ObjectStore named after the Cluster (`cnpg.backup.CnpgBackup`, which
    # also takes base backups) through the barman-cloud plugin.
    wal_archive: bool
    # Node selector, storage class, and control-plane tolerance are selected together.
    profile: ClusterPlacement
    size: str = "5Gi"
    resources: ClusterSpecResources | None = None
    primary_update_method: ClusterSpecPrimaryUpdateMethod | None = None
    resize_in_use_volumes: bool | None = None
    # Log completed statements slower than this environment's configured threshold.
    log_min_duration_statement: str | None = None
    http_body_monitor: bool = False
    database_reader: Mapping[Database, tuple[str, ...]] | None = None
    # PostgreSQL 18's wal_compression setting; None leaves the PostgreSQL default unchanged.
    wal_compression: Literal["off", "pglz", "lz4", "zstd"] | None = None
    # PostgreSQL's own page cache, shared by every database in the Cluster, in MiB. Size the
    # memory request in `resources` to cover it. None leaves the 128 MiB default.
    shared_buffers_mib: int | None = None


class Db(Construct):
    """Shared CNPG Postgres Cluster, its per-service Databases, and the ESO-generated
    credentials for managed roles.
    """

    def __init__(self, scope: Construct, id: str, env: Environment, props: DbProps) -> None:
        super().__init__(scope, id)
        cluster = postgres(env)
        # CNPG initdb owns app. The optional sampler keeps its database when disabled. Environment
        # records live in the Session Dispatcher's database.
        databases = [
            role
            for role in Database
            if role != Database.ENVIRONMENTS and (role != Database.CENTRAL_SAMPLER or env.central_sampler is not None)
        ]
        if not env.threads:
            databases.remove(Database.THREADS)
        roles = [role for role in databases if role != Database.APP]

        for role in roles:
            _role_credentials(self, f"role-credentials-{role}", cluster=cluster, role=role)
        _role_credentials(self, "role-credentials-electric", cluster=cluster, role=_ELECTRIC_ROLE, database_name="app")

        # CLEANUP(added 2026-12-22): Remove these entries, the absent `environments` Database below,
        #   SHADOW_ROLE and Database.ENVIRONMENTS once staging's pg_database has no `environments` row
        #   and pg_roles neither role.
        # Drop the pre-publication copy of the Environment records and its owners. The owning role
        # cannot go before its database; until then CNPG lists it under
        # status.managedRolesStatus.cannotReconcile.
        auxiliary_roles: list[ClusterSpecManagedRoles] = [
            ClusterSpecManagedRoles(name=name, ensure=ClusterSpecManagedRolesEnsure.ABSENT)
            for name in (SHADOW_ROLE, Database.ENVIRONMENTS)
        ]
        if props.database_reader is not None:
            grant_network_policy(self, cluster)
            _role_credentials(
                self, "role-credentials-reader", cluster=cluster, role=READER_ROLE, database_name=Database.APP
            )
            auxiliary_roles.append(
                ClusterSpecManagedRoles(
                    name=READER_ROLE,
                    ensure=ClusterSpecManagedRolesEnsure.PRESENT,
                    login=True,
                    password_secret=ClusterSpecManagedRolesPasswordSecret(name=role_secret_name(READER_ROLE)),
                )
            )
            for database in databases:
                grant_job(
                    self,
                    cluster=cluster,
                    database=database,
                    tables=props.database_reader[database],
                    records=props.database_reader[Database.ENVIRONMENTS]
                    if database == Database.SESSION_DISPATCHER
                    else (),
                )
        if props.http_body_monitor:
            _role_credentials(
                self,
                "role-credentials-http-body-monitor",
                cluster=cluster,
                role=_HTTP_BODY_MONITOR_ROLE,
                database_name="postgres",
            )
            # Reconcile ensure: absent before removing this role so CNPG drops the login.
            auxiliary_roles.append(
                ClusterSpecManagedRoles(
                    name=_HTTP_BODY_MONITOR_ROLE,
                    ensure=ClusterSpecManagedRolesEnsure.PRESENT,
                    login=True,
                    inherit=True,
                    in_roles=["pg_monitor"],
                    password_secret=ClusterSpecManagedRolesPasswordSecret(
                        name=role_secret_name(_HTTP_BODY_MONITOR_ROLE)
                    ),
                )
            )

        postgresql_parameters = {
            "max_slot_wal_keep_size": f"{MAX_SLOT_WAL_KEEP_BYTES >> 30}GB",
            "max_connections": "300",
            # Capture the blocker before the sampler's journal deadline. Keep bind values out
            # of both successful statement logs and error reports.
            "deadlock_timeout": "1s",
            "log_lock_waits": "on",
            "log_parameter_max_length": "0",
            "log_parameter_max_length_on_error": "0",
            # Setting a pg_stat_statements.* parameter makes CNPG preload the library
            # (a restart); each Database below creates the extension. Per-statement WAL
            # and row counts attribute write load to the query that causes it.
            "pg_stat_statements.max": "5000",
            "pg_stat_statements.track": "top",
            # Time every block read and write, so pg_stat_statements and pg_stat_database show
            # how long queries wait on reads, not only how many blocks they read. This tells a
            # read served by the kernel's page cache (microseconds) from one that waits on disk.
            # Costs a clock read per I/O, which is cheap with the TSC clock source; a reload
            # applies it without a restart.
            "track_io_timing": "on",
        }
        if props.log_min_duration_statement is not None:
            postgresql_parameters["log_min_duration_statement"] = props.log_min_duration_statement
        if props.wal_compression is not None:
            postgresql_parameters["wal_compression"] = props.wal_compression
        if props.shared_buffers_mib is not None:
            # Read only at server start: CNPG applies a change with a rolling restart.
            postgresql_parameters["shared_buffers"] = f"{props.shared_buffers_mib}MB"

        custom_queries = None
        if env.central_sampler is not None:
            query_dir = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/agentplane"
            queries = yaml.safe_load((query_dir / "sampler_wal_metrics.yaml").read_text())
            queries["sampler_wal_family"]["query"] = (query_dir / "wal_family.sql").read_text()
            k8s.KubeConfigMap(
                self,
                "sampler-wal-metrics-queries",
                metadata=k8s.ObjectMeta(
                    name=_SAMPLER_WAL_METRICS_CONFIG_MAP, namespace=env.namespace, labels={"cnpg.io/reload": "true"}
                ),
                data={"queries": yaml_config(queries)},
            )
            # Preserve CNPG's standard query ConfigMap while adding the
            # Agentplane-specific queries only to this Cluster.
            custom_queries = [
                ClusterSpecMonitoringCustomQueriesConfigMap(name="cnpg-default-monitoring", key="queries"),
                ClusterSpecMonitoringCustomQueriesConfigMap(name=_SAMPLER_WAL_METRICS_CONFIG_MAP, key="queries"),
            ]

        postgres_cluster = cnpg.cluster(
            self,
            "cluster",
            ref=cluster,
            instances=props.instances,
            image_name=pg_squeeze.POSTGRES_IMAGE,
            image_pull_secrets=[ClusterSpecImagePullSecrets(name=image_automation.GITLAB_PULL_SECRET)],
            profile=props.profile,
            size=props.size,
            resources=props.resources,
            primary_update_method=props.primary_update_method,
            resize_in_use_volumes=props.resize_in_use_volumes,
            # max_slot_wal_keep_size bounds the WAL kept for every slot: Electric's and each
            # standby's CNPG HA slot. A slot past it is invalidated. Electric then purges every
            # shape and stays unready while rebuilding its replication pipeline; a standby, with
            # no WAL archive to fall back on, needs a full re-clone. A switchover's first minute
            # has written over 1 GB of WAL. Keep the budget well above such a burst and well
            # below the volume's free space.
            # Every service Deployment's pools and LISTEN connections, summed at full overflow over
            # its replicas plus a rollout's surge Pod, exceed the default 100; a rejected connection
            # fails requests and can stop background loops such as the History Service fold.
            postgresql=ClusterSpecPostgresql(
                parameters=postgresql_parameters,
                extensions=[pg_squeeze.EXTENSION],
                # Read only at server start: CNPG applies a change with a rolling restart and adds
                # pg_stat_statements itself.
                shared_preload_libraries=[pg_squeeze.NAME],
            ),
            custom_queries_config_map=custom_queries,
            initdb=cnpg.same_owner_initdb("app"),
            wal_archive=props.wal_archive,
            managed=ClusterSpecManaged(
                roles=[
                    ClusterSpecManagedRoles(
                        name=role,
                        ensure=ClusterSpecManagedRolesEnsure.PRESENT,
                        login=True,
                        password_secret=ClusterSpecManagedRolesPasswordSecret(name=role_secret_name(role)),
                    )
                    for role in roles
                ]
                + [
                    ClusterSpecManagedRoles(
                        name=_ELECTRIC_ROLE,
                        ensure=ClusterSpecManagedRolesEnsure.PRESENT,
                        login=True,
                        replication=True,
                        password_secret=ClusterSpecManagedRolesPasswordSecret(name=role_secret_name(_ELECTRIC_ROLE)),
                    )
                ]
                + auxiliary_roles
            ),
        )

        for role in roles:
            cnpg.Database(
                self,
                f"database-{role}",
                metadata=ApiObjectMetadata(name=role.replace("_", "-"), namespace=env.namespace),
                cluster=postgres_cluster,
                name=role,
                owner=role,
                # Disabling the optional sampler must preserve its authored conversations; the Policy
                # Controller's database holds Identity records and the Session Dispatcher's holds
                # Environment records.
                database_reclaim_policy=(
                    DatabaseSpecDatabaseReclaimPolicy.RETAIN
                    if role
                    in {Database.THREADS, Database.CENTRAL_SAMPLER, Database.POLICY, Database.SESSION_DISPATCHER}
                    else DatabaseSpecDatabaseReclaimPolicy.DELETE
                ),
                extensions=[
                    DatabaseSpecExtensions(name="pg_stat_statements", ensure=DatabaseSpecExtensionsEnsure.PRESENT)
                ]
                # The journal tables pg_squeeze rewrites live in these databases.
                + (
                    [DatabaseSpecExtensions(name=pg_squeeze.NAME, ensure=DatabaseSpecExtensionsEnsure.PRESENT)]
                    if role in {Database.CENTRAL_SAMPLER, Database.HISTORY}
                    else []
                ),
            )
        cnpg.Database(
            self,
            "database-retired-environments",
            metadata=ApiObjectMetadata(name=Database.ENVIRONMENTS, namespace=env.namespace),
            cluster=postgres_cluster,
            name=Database.ENVIRONMENTS,
            owner=Database.ENVIRONMENTS,
            ensure=DatabaseSpecEnsure.ABSENT,
        )
