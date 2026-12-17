"""Retention for Langfuse's ClickHouse events: a daily CronJob that drops the monthly partitions of
`langfuse.events_full` and `langfuse.events_core` older than the current month minus
`_RETENTION_MONTHS` ([`langfuse-clickhouse-retention.sh`](langfuse-clickhouse-retention.sh)).

Langfuse's own data retention is Enterprise-only when self-hosted, and Langfuse owns the table
schema, so this deletes data without changing it (no TTL). The raw events stay in the Borg archive
(`llm_archive`).
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from constructs import Construct
from python.runfiles import Runfiles

from cluster.cdk8s import cilium, node_scheduling, pod_policy
from cluster.cdk8s.clickhouse import client
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods

NAME = "langfuse-clickhouse-retention"
PODS = Pods.for_app(namespace="langfuse", name=NAME)
_RETENTION_MONTHS = 3  # the current month plus 3 full months: 90-123 days
_SCRIPT_KEY = "retention.sh"
_SCRIPT = (Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/langfuse-clickhouse-retention.sh").read_text()
_CLICKHOUSE_UID = 101  # the image's `clickhouse` user


def retention(scope: Construct, *, credentials: SecretRef) -> None:
    """`credentials`: Langfuse's ClickHouse account (`username`/`client.PASSWORD_KEY` keys); its
    `ALTER DELETE` grant covers `DROP PARTITION`."""
    config_map = k8s.KubeConfigMap(
        scope,
        "retention-script",
        metadata=k8s.ObjectMeta(name=NAME, namespace=PODS.namespace),
        data={_SCRIPT_KEY: _SCRIPT},
    )
    job = k8s.KubeCronJob(
        scope,
        "retention-cronjob",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=PODS.namespace,
            labels=PODS.selector,
            annotations={
                "description": (
                    "Drops Langfuse ClickHouse event partitions (events_full, events_core) older than the "
                    f"current month minus {_RETENTION_MONTHS} months. Dry run: only lists them."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="30 3 * * *",
            concurrency_policy="Forbid",
            successful_jobs_history_limit=3,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    backoff_limit=2,
                    active_deadline_seconds=3600,
                    template=k8s.PodTemplateSpec(
                        metadata=k8s.ObjectMeta(labels=PODS.selector),
                        spec=k8s.PodSpec(
                            restart_policy="Never",
                            automount_service_account_token=False,
                            enable_service_links=False,
                            security_context=k8s.PodSecurityContext(
                                run_as_non_root=True, run_as_user=_CLICKHOUSE_UID, run_as_group=_CLICKHOUSE_UID
                            ),
                            containers=[
                                k8s.Container(
                                    name="retention",
                                    image=client.IMAGE,
                                    image_pull_policy="IfNotPresent",
                                    command=["/bin/bash", f"/script/{_SCRIPT_KEY}"],
                                    env=[
                                        k8s.EnvVar(name="CLICKHOUSE_HOST", value=client.NATIVE.host),
                                        k8s.EnvVar(name="CLICKHOUSE_PORT", value=str(client.NATIVE.port.number)),
                                        credentials.key("username").env_var("CLICKHOUSE_USER"),
                                        credentials.key(client.PASSWORD_KEY).env_var("CLICKHOUSE_PASSWORD"),
                                        k8s.EnvVar(name="RETENTION_MONTHS", value=str(_RETENTION_MONTHS)),
                                        # CLEANUP(added 2026-12-17): set "false" once a scheduled
                                        #   dry run's log lists only the intended partitions.
                                        k8s.EnvVar(name="DRY_RUN", value="true"),
                                        # clickhouse-client writes its history under $HOME.
                                        k8s.EnvVar(name="HOME", value="/tmp"),
                                    ],
                                    volume_mounts=[
                                        k8s.VolumeMount(name="script", mount_path="/script", read_only=True),
                                        k8s.VolumeMount(name="tmp", mount_path="/tmp"),
                                    ],
                                    # clickhouse-client is the whole server binary; see
                                    # `client.queries_file_container` on why its limit stays at 1Gi.
                                    resources=container_resources(cpu="10m", memory="32Mi", memory_limit="1Gi"),
                                    security_context=k8s.SecurityContext(read_only_root_filesystem=True),
                                )
                            ],
                            volumes=[
                                k8s.Volume(name="script", config_map=k8s.ConfigMapVolumeSource(name=config_map.name)),
                                k8s.Volume(name="tmp", empty_dir=k8s.EmptyDirVolumeSource()),
                            ],
                        ),
                    ),
                )
            ),
        ),
    )
    pod_policy.harden(job)
    pod_policy.place(job, node_scheduling.HIL_OVH)
    NetworkPolicy(
        scope,
        "retention-network-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=PODS.namespace),
        endpoint_selector=PODS.cilium,
        ingress=[],
        egress=[cilium.dns_egress(), client.NATIVE.egress()],
    )
