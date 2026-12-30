"""Langfuse's raw-event archiver (`llm_archive`): its own namespace, a nightly CronJob, its Borg
repository volume, its S3 identity and egress policy. Trigger an extra run by hand:
`kubectl -n llm-archive create job --from=cronjob/<NAME>`.

A namespace apart from `langfuse`, so agents can read the archiver's state and logs without reading
Langfuse's. The Langfuse bucket grants `IDENTITY` read-write (SeaweedFS's `Write` covers delete).
Hand-written beside the generated output: `image-pins/`, whose image-automation marker overrides
the placeholder image tag.
"""

from __future__ import annotations

from pathlib import PurePosixPath

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from constructs import Construct

from cluster.cdk8s import cilium, namespaces, node_scheduling, piraeus_storage, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.seaweedfs import s3
from cluster.cdk8s.seaweedfs.endpoints import S3, S3_HTTP_URL
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods
from llm_archive.settings import Settings
from util.settings_contract import env_name

NAME = "langfuse-archive"
NAMESPACE = "llm-archive"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/{NAMESPACE}"
# IAM identity names are cluster-global; `langfuse-archive` stays claimed in `langfuse`.
IDENTITY = NAMESPACE
# CLEANUP(added 2026-12-25): Unused. Follow cluster/docs/runbooks/seaweedfs_s3_retirement.md, one PR
#   per stage, for its langfuse.py resources: once both CRs have reconciled `reclaimPolicy: Delete`,
#   revoke the bucket grant; then remove the S3Credentials; then, once every filer shows the key
#   revoked, the S3Identity and this name.
LEGACY_IDENTITY = NAME
# The PersistentVolume the Borg repository has lived on since 2026-12-16, released by the claim
# of the same name in `langfuse` (reclaim policy `Retain`) and bound here by name. Recreating it
# would lose the only copy of the days already deleted from the bucket.
_VOLUME = "pvc-79ea1c4d-d7f6-4237-81ef-e9520360933b"
# The tag comes from image-pins/kustomization.yaml.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/llm-archive:unset"
_DATA = PurePosixPath("/var/lib/llm-archive")
_UID = 1000


def chart(app: App, *, bucket: str) -> Chart:
    chart = Chart(app, NAMESPACE, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.AUTO)
    _archiver(chart, namespace=NAMESPACE, bucket=bucket)
    return chart


def _archiver(scope: Construct, *, namespace: str, bucket: str) -> None:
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
    volume = k8s.KubePersistentVolumeClaim(
        scope,
        "archive-volume",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=namespace,
            annotations={
                "description": (
                    "Borg repository of archived Langfuse raw events, and Borg's cache. Archives "
                    "`langfuse-otel-YYYY-MM-DD`: one UTC day of OTel raw events each. Archive "
                    "`langfuse-trace-legacy`: the trace-create events Langfuse wrote under "
                    "`events/langfuse-litellm-project/trace/` from 2026-06-05 to 2026-10-22 (240k files, 68 GB), "
                    "deleted from the bucket after archiving; they repeat data in the OTel events. "
                    "Keys are the S3 keys; each archive's `llm-archive-manifest.jsonl` lists each "
                    "object's size, ETag and LastModified."
                )
            },
        ),
        spec=k8s.PersistentVolumeClaimSpec(
            access_modes=["ReadWriteOnce"],
            storage_class_name=piraeus_storage.HDD_REPLICATED,
            volume_name=_VOLUME,
            resources=k8s.VolumeResourceRequirements(requests={"storage": k8s.Quantity.from_string("400Gi")}),
        ),
    )
    settings = {
        "s3_endpoint_url": S3_HTTP_URL,
        "bucket": bucket,
        # Langfuse's only project (`LANGFUSE_INIT_PROJECT_ID`).
        "prefix": "events/otel/langfuse-litellm-project/",
        "label": "langfuse-otel",
        "repository": str(_DATA / "repository"),
        "live_window_days": "30",
        "delete_source": "true",
        # Bounds the load on SeaweedFS's HDDs (llm_archive/docs/design.md § Operation). At 4 MB/s on
        # 2026-12-25 the busiest, ovh-ns103711, ran ~54%, mostly other volumes. Uncapped it read
        # ~6 MB/s on 2026-12-17, when those HDDs were ~100% busy.
        "max_read_bytes_per_second": str(8_000_000),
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
                    "Archives each finished UTC day of Langfuse raw OTel events into a Borg repository, "
                    f"then deletes archived days older than {settings['live_window_days']} days from the bucket."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="0 2 * * *",
            suspend=False,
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
    NetworkPolicy(
        scope,
        "archive-network-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
        endpoint_selector=pods.cilium,
        ingress=[],
        egress=[cilium.dns_egress(), S3.egress()],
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
