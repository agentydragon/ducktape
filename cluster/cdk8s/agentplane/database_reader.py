"""Reconcile the Agentplane reader's table grants as each service database's owner."""

import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from textwrap import dedent

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from constructs import Construct

from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane.service_database import READER_ROLE, Database
from cluster.cdk8s.cnpg.cluster import POSTGRES_IMAGE, PostgresRef
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef

_LABELS = {"app.kubernetes.io/name": "database-reader-grants"}


@dataclass(frozen=True)
class ReaderTables:
    """The tables the reader may read: each database's public ones, and the Session Dispatcher
    database's `environment_records` schema.
    """

    public: Mapping[Database, tuple[str, ...]]
    environment_records: tuple[str, ...]


_CA_VOLUME = "/etc/postgres-tls"


def grant_sql(tables: Sequence[str], *, role: str = READER_ROLE, schema: str = "public") -> str:
    if schema not in {"public", "environment_records"}:
        raise ValueError("Unexpected reader schema")
    if re.fullmatch(r"[a-z_][a-z0-9_]{0,62}", role) is None:
        raise ValueError("Expected an unquoted PostgreSQL role name")
    if any(re.fullmatch(r"[a-z_][a-z0-9_]{0,62}", name) is None for name in tables):
        raise ValueError(f"Expected unquoted PostgreSQL table names, got {tables!r}")
    table_literals = ", ".join(f"'{name}'" for name in tables)
    schema_grant = (
        f"GRANT USAGE ON SCHEMA {schema} TO {role};" if tables else f"REVOKE USAGE ON SCHEMA {schema} FROM {role};"
    )
    # Lock the relation before checking its owner and kind. A view can read from a table that
    # the view's caller cannot, so allow only ordinary and partitioned tables.
    return dedent(f"""\
        BEGIN;
        SET LOCAL search_path = pg_catalog;
        SET LOCAL standard_conforming_strings = on;
        {schema_grant}
        DO $grants$
        DECLARE
            allowed constant name[] := ARRAY[{table_literals}]::name[];
            relation_name name;
        BEGIN
            FOREACH relation_name IN ARRAY allowed LOOP
                EXECUTE format('LOCK TABLE ONLY {schema}.%I IN ACCESS SHARE MODE', relation_name);
                IF NOT EXISTS (
                    SELECT 1 FROM pg_class
                    WHERE oid = to_regclass(format('{schema}.%I', relation_name))
                      AND relowner = current_user::regrole
                      AND relkind IN ('r', 'p')
                ) THEN
                    RAISE EXCEPTION '{schema}.% must be a table owned by %', relation_name, current_user;
                END IF;
                EXECUTE format('GRANT SELECT ON TABLE {schema}.%I TO {role}', relation_name);
            END LOOP;
            FOR relation_name IN
                SELECT relname FROM pg_class
                WHERE relnamespace = '{schema}'::regnamespace
                  AND relowner = current_user::regrole
                  AND relkind IN ('r', 'p', 'v', 'm', 'f')
                  AND relname <> ALL(allowed)
                  AND EXISTS (
                      SELECT 1 FROM aclexplode(relacl)
                      WHERE grantee = '{role}'::regrole AND privilege_type = 'SELECT'
                  )
            LOOP
                EXECUTE format('REVOKE SELECT ON TABLE {schema}.%I FROM {role}', relation_name);
            END LOOP;
        END
        $grants$;
        COMMIT;
        """)


def grant_network_policy(scope: Construct, cluster: PostgresRef) -> None:
    NetworkPolicy(
        scope,
        "reader-grants-egress",
        metadata=ApiObjectMetadata(name="database-reader-grants-egress", namespace=cluster.namespace),
        endpoint_selector=_LABELS,
        egress=[cilium.dns_egress(), cluster.rw.k8s_egress(same_namespace=True)],
    )


def grant_job(
    scope: Construct,
    *,
    cluster: PostgresRef,
    database: Database,
    tables: Sequence[str],
    role: str = READER_ROLE,
    records: Sequence[str] = (),
) -> None:
    # TODO: Retire these psql Jobs. Have each service reconcile its reader grants after its startup
    # migrations, from an allowlist beside them, without blocking serving. A Goose migration runs
    # once, so it cannot wait for CNPG to create the login or skip deployments without a reader.
    # Apply the list only at the binary's own schema version, or an older replica could revoke a
    # newer release's grants.
    owner_credentials = SecretRef(namespace=cluster.namespace, name=database.secret_name)
    name = "database-reader-grants-" + database.replace("_", "-")
    if role != READER_ROLE:
        name += "-" + role.replace("_", "-")
    # Embed the transaction in the Job template so each allowlist change re-runs provisioning.
    record_grants = grant_sql(records, role=role, schema="environment_records") if records else ""
    script = (
        "until psql --no-psqlrc --no-password --set=ON_ERROR_STOP=1 --file=- <<'SQL'\n"
        f"{grant_sql(tables, role=role)}{record_grants}"
        "SQL\ndo\n  sleep 5\ndone\n"
    )
    k8s.KubeJob(
        scope,
        name,
        metadata=k8s.ObjectMeta(
            name=name,
            namespace=cluster.namespace,
            annotations={
                "description": f"Reconciles {role}'s reviewed table grants on {database}.",
                "kustomize.toolkit.fluxcd.io/force": "enabled",
            },
        ),
        spec=k8s.JobSpec(
            # Retry until CNPG and the service migrations have created the role, DB and tables.
            active_deadline_seconds=1800,
            backoff_limit=0,
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_LABELS),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    restart_policy="Never",
                    node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                    security_context=k8s.PodSecurityContext(
                        run_as_non_root=True, run_as_user=26, seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault")
                    ),
                    containers=[
                        k8s.Container(
                            name="psql",
                            image=POSTGRES_IMAGE,
                            resources=container_resources(cpu="10m", memory="32Mi", memory_limit="128Mi"),
                            command=["/bin/bash", "-c"],
                            args=[script],
                            security_context=k8s.SecurityContext(
                                allow_privilege_escalation=False,
                                capabilities=k8s.Capabilities(drop=["ALL"]),
                                read_only_root_filesystem=True,
                            ),
                            termination_message_policy="FallbackToLogsOnError",
                            env=[
                                k8s.EnvVar(name="PGHOST", value=cluster.rw.host),
                                k8s.EnvVar(name="PGPORT", value=str(cluster.rw.port.number)),
                                k8s.EnvVar(name="PGDATABASE", value=database),
                                k8s.EnvVar(name="PGUSER", value=database),
                                owner_credentials.key("password").env_var("PGPASSWORD"),
                                k8s.EnvVar(name="PGCONNECT_TIMEOUT", value="5"),
                                k8s.EnvVar(name="PGOPTIONS", value="-c statement_timeout=30s -c lock_timeout=5s"),
                                k8s.EnvVar(name="PGSSLMODE", value="verify-full"),
                                k8s.EnvVar(name="PGSSLROOTCERT", value=f"{_CA_VOLUME}/ca.crt"),
                            ],
                            volume_mounts=[k8s.VolumeMount(name="ca", mount_path=_CA_VOLUME, read_only=True)],
                        )
                    ],
                    volumes=[
                        k8s.Volume(
                            name="ca",
                            secret=k8s.SecretVolumeSource(
                                secret_name=f"{cluster.name}-ca", items=[k8s.KeyToPath(key="ca.crt", path="ca.crt")]
                            ),
                        )
                    ],
                ),
            ),
        ),
    )
