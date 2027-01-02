"""CNPG projection, retry-safe Restic import jobs, and owner-authenticated archive browser."""

from __future__ import annotations

from pathlib import PurePosixPath

from cdk8s import ApiObject, ApiObjectMetadata, App, Chart, Duration, JsonPatch, Size
from cdk8s_plus_34 import (
    ContainerResources,
    ContainerSecurityContextProps,
    Cpu,
    CpuResources,
    Deployment,
    DeploymentStrategy,
    EnvValue,
    ImagePullPolicy,
    LabelSelector,
    MemoryResources,
    Pods as PodSelector,
    PodSecurityContextProps,
    Probe,
    Secret,
    Service,
    k8s,
)
from cnpg_cluster_crds.io.cnpg.postgresql import ClusterSpecPostgresql
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from ai_session_archive.web_settings import WebSettings
from cluster.cdk8s import (
    cilium,
    disruption_budget,
    node_scheduling,
    piraeus_storage,
    pod_policy,
    probes,
    public_web_pki,
)
from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import (
    Kustomization,
    RenderedDirectory,
    SecretGeneratorArgs,
    flux_kustomization,
    flux_kustomization_depends_on_many,
)
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, IMAGE_PINS_ROOT
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.session_backup import app as session_backup_app
from cluster.cdk8s.volume_claim import volume_claim
from util.settings_contract import env_name

NAME = "ai-session-archive"
NAMESPACE = session_backup_app.NAMESPACE
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{IMAGE_PINS_ROOT}/ai-session-archive-image-pins"
HOSTNAME = "ai-session-archive.allegedly.works"
DATABASE = cluster.PostgresRef.generated(name="session-archive-db-hdd", namespace=NAMESPACE)
_WEB_IMAGE = f"{image_automation.GITLAB_REGISTRY}/ai-session-archive-web:unset"
_IMPORTER_IMAGE = f"{image_automation.GITLAB_REGISTRY}/ai-session-archive-importer:unset"
_OIDC = SecretRef(namespace=NAMESPACE, name="ai-session-archive-oidc")
_CREDENTIALS_PATH = PurePosixPath("/run/session-backup/session-backup.yaml")
CREDENTIALS_SOURCE = "session-backup.sops.yaml"
CREDENTIALS = SecretGeneratorArgs(
    name="session-backup-importer-credentials",
    namespace=NAMESPACE,
    files=[f"{_CREDENTIALS_PATH.name}={CREDENTIALS_SOURCE}"],
)
_WEB = ServiceRef.for_app(namespace=NAMESPACE, name=NAME, port=Port(name="http", number=8080))
IMPORTER = Pods.for_app(namespace=NAMESPACE, name=f"{NAME}-importer")
# A subdirectory, because the volume's root also holds ext4's root-owned lost+found.
_RESTIC_CACHE_MOUNT = PurePosixPath("/var/cache/restic")
_RESTIC_CACHE_DIR = _RESTIC_CACHE_MOUNT / "cache"
_CLAUDE_ROOT = "/.claude"
_CODEX_ROOT = "/.codex"
# Every run starts a pod on the hard-disk nodes, so run no more often than the archive needs.
_SOURCE_HOSTS = (
    ("wyrm2", "Wyrm2", "2 * * * *"),
    ("rugged", "Rugged", "22 * * * *"),
    ("iguana", "Iguana", "42 * * * *"),
)
_UID = 1000


def _database(chart: Chart) -> None:
    cluster.cluster(
        chart,
        "archive-database",
        ref=DATABASE,
        annotations={
            "description": "Disposable, Restic-derived view of workstation AI session history.",
            "cnpg.io/skipWalArchiving": "enabled",
        },
        profile=cluster.OVH_PIRAEUS_HDD,
        # The archive grew about 1.3 GiB/day through 2026-12; the volume sits in one node's HDD pool.
        size="250Gi",
        instances=1,
        # The default 5s replication timeouts disconnect the HDD standby during
        # observed multi-second storage and network stalls.
        postgresql=ClusterSpecPostgresql(parameters={"wal_sender_timeout": "60s", "wal_receiver_timeout": "60s"}),
        # Created by pg_basebackup; initdb names the cloned app role CNPG reconciles.
        initdb=cluster.same_owner_initdb("ai_session_archive"),
        # The Restic snapshots are the durable backup; this database is a rebuildable projection.
        wal_archive=False,
    )


def _migration_container() -> k8s.Container:
    return k8s.Container(
        name="migrate-database",
        image=_IMPORTER_IMAGE,
        args=["--migrate-database"],
        image_pull_policy="IfNotPresent",
        env=[DATABASE.app_secret.key("uri").env_var("DATABASE_URL")],
        resources=container_resources(cpu="50m", memory="128Mi", memory_limit="512Mi"),
    )


def _web_environment(chart: Chart) -> dict[str, EnvValue]:
    return {
        env_name(WebSettings, "database_url"): DATABASE.app_secret.key("uri").env_value(chart, "database-url-ref"),
        env_name(WebSettings, "public_base_url"): EnvValue.from_value(f"https://{HOSTNAME}"),
        env_name(WebSettings, "port"): EnvValue.from_value(str(_WEB.pod_port)),
        # OIDC discovery runs on httpx2, which verifies against the system trust store.
        "SSL_CERT_FILE": EnvValue.from_value(public_web_pki.CA_FILE),
        **{
            env_name(WebSettings, field): _OIDC.key(env_name(WebSettings, field)).env_value(chart, f"{field}-ref")
            for field in (
                "oidc_issuer",
                "oidc_client_id",
                "oidc_client_secret",
                "oidc_session_secret",
                "oidc_allowed_subject",
            )
        },
    }


def _web(chart: Chart) -> None:
    workload = Deployment(
        chart,
        "web-deployment",
        metadata=ApiObjectMetadata(
            name=NAME,
            namespace=NAMESPACE,
            labels=_WEB.pods.selector,
            annotations={"description": "Owner-authenticated browser and API for the session archive."},
        ),
        pod_metadata=ApiObjectMetadata(labels=_WEB.pods.selector),
        replicas=2,
        strategy=DeploymentStrategy.rolling_update(),
        select=False,
        enable_service_links=True,
        docker_registry_auth=Secret.from_secret_name(chart, "gitlab-pull-secret", image_automation.GITLAB_PULL_SECRET),
        security_context=PodSecurityContextProps(ensure_non_root=True, user=_UID, group=_UID, fs_group=_UID),
    )
    # Deployment selectors are immutable, so keep the existing labels.
    workload.select(LabelSelector.of(labels=_WEB.pods.selector))
    web = workload.add_container(
        name=NAME,
        image=_WEB_IMAGE,
        image_pull_policy=ImagePullPolicy.IF_NOT_PRESENT,
        env_variables=_web_environment(chart),
        ports=[_WEB.container_port()],
        readiness=Probe.from_http_get("/healthz", port=_WEB.pod_port, period_seconds=Duration.seconds(10)),
        liveness=probes.http_probe("/healthz", port=_WEB.pod_port, initial_delay_seconds=30, period_seconds=20),
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(50)),
            memory=MemoryResources(request=Size.mebibytes(256), limit=Size.gibibytes(1)),
        ),
        # The Aspect launcher materializes its runtime venv under runfiles at startup.
        security_context=ContainerSecurityContextProps(read_only_root_filesystem=False),
    )
    public_web_pki.mount(chart, web)
    # This core typed container is also shared by the importer CronJobs below.
    ApiObject.of(workload).add_json_patch(JsonPatch.add("/spec/template/spec/initContainers", [_migration_container()]))
    pod_policy.harden(workload)
    pod_policy.place(workload, node_scheduling.HIL_OVH)
    disruption_budget.add_disruption_budget(chart, "web-disruption-budget", name=_WEB.name, pods=_WEB.pods)

    Service(
        chart,
        "web-service",
        metadata=ApiObjectMetadata(name=_WEB.name, namespace=NAMESPACE, labels=_WEB.labels),
        selector=PodSelector.select(chart, "web-pods", labels=_WEB.pods.selector),
        ports=[_WEB.service_port()],
    )
    https_route(
        chart,
        "web-route",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        hostnames=[HOSTNAME],
        backend=_WEB,
        hsts=True,
        listener=None,
    )


def _importer_job(chart: Chart, host: str, display_name: str, schedule: str) -> k8s.KubeCronJob:
    labels = {**IMPORTER.selector, "app.kubernetes.io/instance": host}
    credentials_volume = k8s.Volume(
        name="restic-credentials",
        secret=k8s.SecretVolumeSource(
            secret_name=CREDENTIALS.name,
            default_mode=0o440,
            items=[k8s.KeyToPath(key=_CREDENTIALS_PATH.name, path=_CREDENTIALS_PATH.name)],
        ),
    )
    # One claim per host: ReadWriteOnce, and a long import of one host must not block the others.
    cache_claim = volume_claim(
        chart,
        f"restic-cache-{host}-claim",
        name=f"{NAME}-restic-cache-{host}",
        namespace=NAMESPACE,
        # Attaches over the network from any OVH node, so the job stays free to run on any of them.
        storage_class=piraeus_storage.SSD_REPLICATED,
        size="5Gi",
        annotations={"description": f"Rebuildable Restic cache for the {host} session import."},
    )
    cache_volume = k8s.Volume(
        name="restic-cache", persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(claim_name=cache_claim.name)
    )
    job = k8s.KubeCronJob(
        chart,
        f"import-{host}-cronjob",
        metadata=k8s.ObjectMeta(
            name=f"{NAME}-import-{host}",
            namespace=NAMESPACE,
            labels=labels,
            annotations={"description": f"Retry-safe import of every retained {host} Restic snapshot."},
        ),
        spec=k8s.CronJobSpec(
            schedule=schedule,
            concurrency_policy="Forbid",
            successful_jobs_history_limit=1,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    backoff_limit=2,
                    # Finished Jobs (and their pods) are only kept for debugging;
                    # without a TTL the failedJobsHistoryLimit pods linger for
                    # days and drown out live failures in pod listings.
                    ttl_seconds_after_finished=172800,
                    # Initial replay may span many schedules; a failed job can be retried next cycle.
                    active_deadline_seconds=604800,
                    template=k8s.PodTemplateSpec(
                        metadata=k8s.ObjectMeta(labels=labels),
                        spec=k8s.PodSpec(
                            automount_service_account_token=False,
                            restart_policy="Never",
                            image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                            security_context=k8s.PodSecurityContext(
                                run_as_non_root=True,
                                run_as_user=_UID,
                                run_as_group=_UID,
                                fs_group=_UID,
                                # The cache holds thousands of small files; don't walk them on every mount.
                                fs_group_change_policy="OnRootMismatch",
                                seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                            ),
                            init_containers=[_migration_container()],
                            containers=[
                                k8s.Container(
                                    name="import",
                                    image=_IMPORTER_IMAGE,
                                    image_pull_policy="IfNotPresent",
                                    args=[
                                        "--machine-id",
                                        host,
                                        "--display-name",
                                        display_name,
                                        "--claude-root",
                                        _CLAUDE_ROOT,
                                        "--codex-root",
                                        _CODEX_ROOT,
                                        "--credentials-file",
                                        str(_CREDENTIALS_PATH),
                                        "--dedicated-restic-cache-volume",
                                    ],
                                    env=[
                                        DATABASE.app_secret.key("uri").env_var("DATABASE_URL"),
                                        k8s.EnvVar(
                                            name="RESTIC_REPOSITORY",
                                            value=f"rest:{session_backup_app.SERVER.url}/{host}",
                                        ),
                                        k8s.EnvVar(name="RESTIC_CACHE_DIR", value=str(_RESTIC_CACHE_DIR)),
                                    ],
                                    resources=container_resources(
                                        cpu="250m", memory="512Mi", cpu_limit="2", memory_limit="2Gi"
                                    ),
                                    volume_mounts=[
                                        k8s.VolumeMount(
                                            name=credentials_volume.name,
                                            mount_path=str(_CREDENTIALS_PATH.parent),
                                            read_only=True,
                                        ),
                                        k8s.VolumeMount(name=cache_volume.name, mount_path=str(_RESTIC_CACHE_MOUNT)),
                                    ],
                                    # The Aspect launcher materializes its runtime venv under runfiles at startup.
                                    security_context=k8s.SecurityContext(read_only_root_filesystem=False),
                                )
                            ],
                            volumes=[credentials_volume, cache_volume],
                        ),
                    ),
                )
            ),
        ),
    )
    pod_policy.harden(job)
    pod_policy.place(job, node_scheduling.HIL_OVH)
    return job


def _network_policies(chart: Chart) -> None:
    NetworkPolicy(
        chart,
        "web-network-policy",
        metadata=ApiObjectMetadata(name=f"{NAME}-web", namespace=NAMESPACE),
        endpoint_selector=_WEB.pods.cilium,
        ingress=[IngressRule.from_gateway(_WEB.pod_port)],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            cilium.egress_via_gateway("auth.allegedly.works"),
            DATABASE.rw.k8s_egress(same_namespace=True),
        ],
    )
    NetworkPolicy(
        chart,
        "importer-network-policy",
        metadata=ApiObjectMetadata(name=f"{NAME}-importer", namespace=NAMESPACE),
        endpoint_selector=IMPORTER.cilium,
        ingress=[],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            session_backup_app.SERVER.egress(),
            DATABASE.rw.k8s_egress(same_namespace=True),
        ],
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    _database(chart)
    _web(chart)
    for host, display_name, schedule in _SOURCE_HOSTS:
        _importer_job(chart, host, display_name, schedule)
    _network_policies(chart)
    return chart


def archive(
    chart: Chart,
    directory: RenderedDirectory,
    session_backup_kustomization: Kustomization,
    cnpg_kustomization: Kustomization,
    external_secrets_operator: Kustomization,
    sso_providers: Kustomization,
    forgejo_image_automation: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        timeout="30m",
        target_namespace=NAMESPACE,
        depends_on=flux_kustomization_depends_on_many(
            session_backup_kustomization,
            cnpg_kustomization,
            external_secrets_operator,
            sso_providers,
            forgejo_image_automation,
        ),
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        description="Disposable CNPG-backed view of Restic session imports and owner-authenticated browser.",
    )
