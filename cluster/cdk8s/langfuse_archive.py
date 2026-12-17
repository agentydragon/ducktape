"""Langfuse's raw-event archiver (`llm_archive`): a suspended CronJob, its Borg repository volume, its
S3 identity and egress policy, plus a one-off Job archiving a retired prefix (`_trace_legacy`). Trigger a run by hand: `kubectl -n langfuse create job --from=cronjob/<NAME>`.

Rendered into the `langfuse` unit; the bucket grants `IDENTITY` read-write (SeaweedFS's `Write`
covers delete).
"""

from __future__ import annotations

from pathlib import PurePosixPath

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from constructs import Construct

from cluster.cdk8s import cilium, node_scheduling, piraeus_storage, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.forgejo_registry import image_automation
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.seaweedfs import s3
from cluster.cdk8s.seaweedfs.endpoints import S3, S3_HTTP_URL
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods
from llm_archive.settings import PrefixSettings, Settings
from util.settings_contract import env_name

NAME = "langfuse-archive"
IDENTITY = NAME
# The tag comes from image-pins/kustomization.yaml.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/llm-archive:unset"
_DATA = PurePosixPath("/var/lib/llm-archive")
_UID = 1000


def archiver(scope: Construct, *, namespace: str, bucket: str) -> None:
    pods = Pods.for_app(namespace=namespace, name=NAME)
    credentials = SecretRef(namespace=namespace, name=f"{NAME}-s3-credentials")
    s3.identity(scope, "archive-identity", name=IDENTITY, namespace=namespace)
    s3.credentials(
        scope,
        "archive-credentials",
        identity=IDENTITY,
        namespace=namespace,
        secret=credentials.name,
        key_fields=s3.AWS_ENV_KEY_FIELDS,
    )
    volume = _volume(
        scope,
        "archive-volume",
        namespace=namespace,
        name=NAME,
        size="400Gi",
        description="Borg repository of archived Langfuse raw events, and Borg's cache.",
    )
    settings = {
        "s3_endpoint_url": S3_HTTP_URL,
        "bucket": bucket,
        # Langfuse's only project (`LANGFUSE_INIT_PROJECT_ID`).
        "prefix": "events/otel/langfuse-litellm-project/",
        "label": "langfuse-otel",
        "repository": str(_DATA / "repository"),
        "live_window_days": "90",
        "delete_source": "false",
    }
    job = k8s.KubeCronJob(
        scope,
        "archive-cronjob",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=namespace,
            labels=pods.selector,
            annotations={
                "description": (
                    "Archives each finished UTC day of Langfuse raw OTel events into a Borg repository. "
                    "Suspended: runs only when triggered by hand."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="0 2 * * *",
            suspend=True,
            concurrency_policy="Forbid",
            successful_jobs_history_limit=3,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    backoff_limit=1,
                    # The first run archives every day in the bucket; each day commits on its own.
                    active_deadline_seconds=7 * 86400,
                    template=_pod_template(
                        pods=pods,
                        credentials=credentials,
                        command="days",
                        env={env_name(Settings, field): value for field, value in settings.items()},
                        claim_name=volume.name,
                    ),
                )
            ),
        ),
    )
    pod_policy.harden(job)
    pod_policy.place(job, node_scheduling.HIL_OVH)
    _trace_legacy(scope, namespace=namespace, bucket=bucket, pods=pods, credentials=credentials)
    NetworkPolicy(
        scope,
        "archive-network-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
        endpoint_selector=pods.cilium,
        ingress=[],
        egress=[cilium.dns_egress(), S3.egress()],
    )


_TRACE_LEGACY = "langfuse-trace-legacy"


def _trace_legacy(scope: Construct, *, namespace: str, bucket: str, pods: Pods, credentials: SecretRef) -> None:
    """One-off: Langfuse wrote trace-create events to `events/<project>/trace/<traceId>/` until
    2026-10-22. They have no day folders, so the CronJob cannot take them; this Job archives the
    whole prefix once into its own repository and deletes it from the bucket."""
    volume = _volume(
        scope,
        "trace-legacy-volume",
        namespace=namespace,
        name=f"{_TRACE_LEGACY}-archive",
        size="50Gi",
        description=(
            f"Borg repository with one archive, `{_TRACE_LEGACY}`: the trace-create events Langfuse wrote to "
            f"bucket `{bucket}` under `events/langfuse-litellm-project/trace/` from 2026-06-05 to 2026-10-22 "
            "(240k files, 68 GB), archived and then deleted from the bucket by Job "
            f"`{_TRACE_LEGACY}-archive`. They repeat data held in the OTel raw events (PVC `langfuse-archive`); "
            "kept as a safety copy. Keys are the S3 keys; `llm-archive-manifest.jsonl` lists each object's "
            f"size, ETag and LastModified. Restore: `borg extract <repository>::{_TRACE_LEGACY}`."
        ),
    )
    settings = {
        "s3_endpoint_url": S3_HTTP_URL,
        "bucket": bucket,
        "prefix": "events/langfuse-litellm-project/trace/",
        "archive": _TRACE_LEGACY,
        "repository": str(_DATA / "repository"),
        "delete_source": "true",
    }
    # CLEANUP(added 2026-12-17): remove this Job (keep the volume) once it has completed and
    #   `borg list` on the volume shows `langfuse-trace-legacy`.
    job = k8s.KubeJob(
        scope,
        "trace-legacy-job",
        metadata=k8s.ObjectMeta(
            name=f"{_TRACE_LEGACY}-archive",
            namespace=namespace,
            labels=pods.selector,
            annotations={
                "description": (
                    "One-off: archives Langfuse's retired trace-create events into a Borg repository, "
                    "then deletes them from the bucket."
                ),
                # A Job's pod template is immutable: Flux recreates the Job when image automation
                # bumps the tag. The first Job, created before the image with `cli prefix` is
                # pinned, fails settings validation (no `LLM_ARCHIVE_LABEL`) without touching the
                # bucket; reruns are idempotent (`run_prefix`).
                "kustomize.toolkit.fluxcd.io/force": "enabled",
            },
        ),
        spec=k8s.JobSpec(
            backoff_limit=1,
            active_deadline_seconds=2 * 86400,
            template=_pod_template(
                pods=pods,
                credentials=credentials,
                command="prefix",
                env={env_name(PrefixSettings, field): value for field, value in settings.items()},
                claim_name=volume.name,
            ),
        ),
    )
    pod_policy.harden(job)
    pod_policy.place(job, node_scheduling.HIL_OVH)


def _volume(
    scope: Construct, id: str, *, namespace: str, name: str, size: str, description: str
) -> k8s.KubePersistentVolumeClaim:
    return k8s.KubePersistentVolumeClaim(
        scope,
        id,
        metadata=k8s.ObjectMeta(name=name, namespace=namespace, annotations={"description": description}),
        spec=k8s.PersistentVolumeClaimSpec(
            access_modes=["ReadWriteOnce"],
            storage_class_name=piraeus_storage.HDD_REPLICATED,
            resources=k8s.VolumeResourceRequirements(requests={"storage": k8s.Quantity.from_string(size)}),
        ),
    )


def _pod_template(
    *, pods: Pods, credentials: SecretRef, command: str, env: dict[str, str], claim_name: str
) -> k8s.PodTemplateSpec:
    """An archiver pod running `cli <command>` with `env`, its repository and Borg's state on
    `claim_name`."""
    return k8s.PodTemplateSpec(
        metadata=k8s.ObjectMeta(labels=pods.selector),
        spec=k8s.PodSpec(
            restart_policy="Never",
            # Room for Borg to roll back its transaction after SIGTERM.
            termination_grace_period_seconds=120,
            automount_service_account_token=False,
            image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
            security_context=k8s.PodSecurityContext(
                run_as_non_root=True, run_as_user=_UID, run_as_group=_UID, fs_group=_UID
            ),
            containers=[
                k8s.Container(
                    name="archive",
                    image=_IMAGE,
                    image_pull_policy="IfNotPresent",
                    args=[command],
                    env=[
                        *(k8s.EnvVar(name=name, value=value) for name, value in env.items()),
                        k8s.EnvVar(name="BORG_BASE_DIR", value=str(_DATA / "borg-home")),
                        # Borg records a user in each archive; the image has no passwd entry for
                        # `_UID`, and `getpass.getuser()` reads `USER` before looking one up.
                        k8s.EnvVar(name="USER", value=NAME),
                        # The one-file Borg binary unpacks itself here on every call.
                        k8s.EnvVar(name="TMPDIR", value="/tmp"),
                        *(
                            credentials.key(key).env_var(key)
                            for key in (s3.AWS_ENV_KEY_FIELDS.access_key, s3.AWS_ENV_KEY_FIELDS.secret_key)
                        ),
                    ],
                    volume_mounts=[
                        k8s.VolumeMount(name="data", mount_path=str(_DATA)),
                        k8s.VolumeMount(name="tmp", mount_path="/tmp"),
                    ],
                    # Borg holds its chunk index in memory, ~100 B per unique chunk: tens of
                    # millions of ~5 KiB chunks once the backlog is archived.
                    resources=container_resources(cpu="500m", memory="1Gi", cpu_limit="2", memory_limit="8Gi"),
                    # The Aspect launcher materializes its runtime venv under runfiles at startup.
                    security_context=k8s.SecurityContext(read_only_root_filesystem=False),
                )
            ],
            volumes=[
                k8s.Volume(
                    name="data", persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(claim_name=claim_name)
                ),
                k8s.Volume(name="tmp", empty_dir=k8s.EmptyDirVolumeSource(size_limit=k8s.Quantity.from_string("2Gi"))),
            ],
        ),
    )
