"""The Attic Nix binary cache (`cache.allegedly.works`): the server and its Postgres,
the cache bootstrap Job, and hourly JWT rotation.

cdk8s writes the directory Kustomization and the typed rotator roster. The native
`server.toml`, SOPS Secrets, and `image-pins/kustomization.yaml` remain hand-written beside
them; the image-pins Component supplies the rotator image tag (cluster/cdk8s/AGENTS.md §
image-pins).
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ClusterRole, ClusterRolePolicyRule, ServiceAccount, k8s
from cnpg_cluster_crds.io.cnpg.postgresql import Cluster, ClusterSpecPostgresql
from constructs import Construct
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
    ExternalSecretSpecTargetTemplate,
)
from seaweed_bucket_crds.com.seaweedfs.seaweed import BucketSpecPlacement, BucketSpecQuota, BucketSpecQuotaSize

from cluster.cdk8s import api_resource, external_creds, namespaces, node_scheduling, piraeus_storage, public_web_pki
from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import ConfigMapArgs
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.github_secrets_sync import workspace
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.nix_cache import ci_token
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, remote_data
from cluster.cdk8s.seaweedfs import s3
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.volume_claim import volume_claim
from cluster.cdk8s.vpa_policy import VPA_RESOURCE_POLICY_ANNOTATION, ContainerPolicy, resource_policy_annotation
from cluster.rotators.attic_jwt_rotation.config import (
    Config,
    KubernetesDestination,
    KubernetesSecretDestination,
    SopsDestination,
    Token,
    WorkspaceNotification,
)

NAME = "attic"
NAMESPACE = "nix-cache"
HOSTNAME = "cache.allegedly.works"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/nix-cache"
SERVICE = ServiceRef(
    name=NAME, port=Port(name="http", number=8080), pods=Pods.for_app(namespace=NAMESPACE, name="attic-next")
)
DATABASE = cluster.PostgresRef.generated(name="attic-db", namespace=NAMESPACE)
_GITHUB_PAT = SecretRef(namespace=NAMESPACE, name="github-secrets-sync-pat")
_ROTATOR = "attic-jwt-rotator"
# Placeholder tag; image-pins/kustomization.yaml sets the real one.
_ROTATOR_IMAGE = f"{image_automation.GITLAB_REGISTRY}/attic-jwt-rotation:unset"
_ROTATORS_CONFIG_MAP = "attic-rotators-config"
_NEXT = "attic-next"
_NEXT_CONFIG_MAP = "attic-local-config"
_CACHE_DATABASE = "attic_s3"
_LOCAL_DATABASE = "attic_local"
_NEXT_STORAGE = "attic-local-storage"
_NEXT_LABELS = {"app.kubernetes.io/name": _NEXT}

ROTATOR_CONFIG = Config(
    attic_deployment="deploy/attic-next",
    tokens=[
        *[
            Token(
                name=f"{sub} attic reader",
                sub=sub,
                validity="1 year",
                pull=["main", "gaffer"],
                destination=SopsDestination(sops_file=Path(secret_file)),
            )
            for sub, secret_file in [
                ("wyrm2", "secrets/hosts/wyrm2-attic.yaml"),
                ("rugged", "secrets/hosts/rugged-attic.yaml"),
                ("iguana", "secrets/hosts/iguana-attic.yaml"),
                ("atlas", "secrets/hosts/atlas-attic.yaml"),
                ("gecko", "secrets/hosts/gecko-attic.yaml"),
                ("agent-box", "secrets/hosts/agent-box-attic.yaml"),
                ("claude-web", "secrets/claude-web-attic.yaml"),
                ("haku", "secrets/haku-attic.yaml"),
            ]
        ],
        # CI reads main and gaffer for Nix substituter access. Public is an
        # anonymous-readable bootstrap cache required before CI credentials exist.
        Token(
            name="ducktape CI attic writer (main)",
            destination=KubernetesDestination(
                secret=KubernetesSecretDestination(
                    namespace=ci_token.WRITER.namespace, name=ci_token.WRITER.name, key=ci_token.WRITER_TOKEN.key
                ),
                notification=WorkspaceNotification(
                    workspace=workspace.NAME, annotation_key="ducktape.allegedly.works/attic-token-version"
                ),
            ),
            sub="ducktape-ci",
            validity="1 year",
            pull=["main", "gaffer"],
            push=["main", "public"],
        ),
        Token(
            name="ducktape CI attic reader",
            destination=KubernetesDestination(
                secret=KubernetesSecretDestination(
                    namespace=ci_token.READER.namespace, name=ci_token.READER.name, key=ci_token.READER_TOKEN.key
                ),
                notification=WorkspaceNotification(
                    workspace=workspace.NAME, annotation_key="ducktape.allegedly.works/attic-reader-token-version"
                ),
            ),
            sub="ducktape-ci-reader",
            validity="1 year",
            pull=["main", "gaffer"],
            push=[],
        ),
        Token(
            name="gaffer CI attic writer",
            sub="gaffer-ci",
            validity="1 year",
            pull=["gaffer"],
            push=["gaffer"],
            destination=KubernetesDestination(
                secret=KubernetesSecretDestination(
                    namespace=ci_token.GAFFER_WRITER.namespace,
                    name=ci_token.GAFFER_WRITER.name,
                    key=ci_token.GAFFER_WRITER_TOKEN.key,
                ),
                notification=WorkspaceNotification(
                    workspace=workspace.NAME, annotation_key="gaffer.allegedly.works/attic-token-version"
                ),
            ),
        ),
    ],
)

NEXT_CONFIG_MAP = ConfigMapArgs(name=_NEXT_CONFIG_MAP, namespace=NAMESPACE, files=["server.toml=server-local.toml"])


ROTATORS_CONFIG_MAP = ConfigMapArgs(
    name=_ROTATORS_CONFIG_MAP, namespace=NAMESPACE, data={"rotators.yaml": yaml_config(ROTATOR_CONFIG)}
)


def _database(scope: Construct) -> Cluster:
    return cluster.cluster(
        scope,
        "db",
        ref=DATABASE,
        image_name=None,
        profile=cluster.OVH_PIRAEUS_SSD,
        # Leave room for the old and replacement cache databases to coexist during migration.
        size="24Gi",
        resize_in_use_volumes=True,
        instances=2,
        initdb=cluster.same_owner_initdb("attic"),
        # Cache metadata is rebuildable, so this cluster is not backed up.
        wal_archive=False,
        # Attic autocommits several statements per ~64 KiB chunk. With a commit per fsync on the HDD
        # tier, a large upload saturated the disk until Attic's 10-connection pool timed out (a 500).
        # A crash loses under a second of commits: cache rows a client re-pushes.
        postgresql=ClusterSpecPostgresql(parameters={"synchronous_commit": "off"}),
    )


def _service(scope: Construct) -> None:
    k8s.KubeService(
        scope,
        "service",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE),
        spec=k8s.ServiceSpec(type="ClusterIP", ports=[SERVICE.k8s_service_port()], selector=SERVICE.pods.selector),
    )
    https_route(
        scope,
        "route",
        metadata=ApiObjectMetadata(name=NAMESPACE, namespace=NAMESPACE),
        hostnames=[HOSTNAME],
        backend=SERVICE,
        hsts=False,
        listener=None,
    )


def _server(scope: Construct, postgres: Cluster, *, storage: s3.PrivateBucket) -> None:
    # CLEANUP(added 2026-12-19): Remove `attic-local-database`, `attic_local` and `attic-local-storage` once the
    #   S3-backed server has served a full 7-day retention period without a rollback to the local volume.
    cluster.Database(
        scope,
        "local-database",
        metadata=ApiObjectMetadata(name="attic-local-database", namespace=NAMESPACE),
        cluster=postgres,
        name=_LOCAL_DATABASE,
        owner="attic",
    )
    cluster.Database(
        scope,
        "s3-database",
        metadata=ApiObjectMetadata(name="attic-s3-database", namespace=NAMESPACE),
        cluster=postgres,
        name=_CACHE_DATABASE,
        owner="attic",
    )
    volume_claim(
        scope,
        "local-storage",
        name=_NEXT_STORAGE,
        namespace=NAMESPACE,
        storage_class=piraeus_storage.HDD_REPLICATED,
        size="100Gi",
    )
    k8s.KubeDeployment(
        scope,
        "candidate-deployment",
        metadata=k8s.ObjectMeta(
            name=_NEXT,
            namespace=NAMESPACE,
            annotations={
                # GC can inflate VPA's recommendation beyond a node's free reservation,
                # leaving the single-replica cache unschedulable. Keep the existing
                # memory reservation while VPA continues sizing CPU.
                VPA_RESOURCE_POLICY_ANNOTATION: resource_policy_annotation(
                    ContainerPolicy.cpu_and_memory_requests_only(
                        "attic", memory_floor="1280Mi", memory_ceiling="1280Mi"
                    )
                )
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=_NEXT_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_NEXT_LABELS),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                    tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
                    security_context=k8s.PodSecurityContext(fs_group=1000, fs_group_change_policy="OnRootMismatch"),
                    containers=[
                        k8s.Container(
                            name=NAME,
                            # Match the running server, so testing the new backend does not upgrade Attic.
                            image="ghcr.io/zhaofengli/attic@sha256:18574aba70fc89d2b695273fbe2e7b2f8ad7e8e786b4cc535124fbe14bada1d0",
                            security_context=k8s.SecurityContext(
                                run_as_user=1000,
                                run_as_group=1000,
                                run_as_non_root=True,
                                allow_privilege_escalation=False,
                                capabilities=k8s.Capabilities(drop=["ALL"]),
                                seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                            ),
                            env=[
                                # Attic's default EnvFilter hides its GC lifecycle logs. Keep
                                # errors from every target while exposing the startup GC phases.
                                # Do not enable tower_http::trace: it logs full request URIs.
                                k8s.EnvVar(name="RUST_LOG", value="error,attic_server::gc=info"),
                                k8s.EnvVar(
                                    name="ATTIC_SERVER_DATABASE_URL",
                                    value=f"postgresql://{DATABASE.rw.authority}/{_CACHE_DATABASE}",
                                ),
                                DATABASE.app_secret.key("username").env_var("PGUSER"),
                                DATABASE.app_secret.key("password").env_var("PGPASSWORD"),
                                SecretRef(namespace=NAMESPACE, name="attic-jwt-token")
                                .key("jwt-token")
                                .env_var("ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64"),
                                storage.access_key.env_var("AWS_ACCESS_KEY_ID"),
                                storage.secret_key.env_var("AWS_SECRET_ACCESS_KEY"),
                            ],
                            args=["-f", "/config/server.toml", "--mode", "monolithic"],
                            ports=[SERVICE.k8s_container_port()],
                            resources=container_resources(cpu="50m", memory="1280Mi", memory_limit="8Gi"),
                            volume_mounts=[
                                k8s.VolumeMount(name="config", mount_path="/config", read_only=True),
                                k8s.VolumeMount(name="tmp", mount_path="/tmp"),
                            ],
                            liveness_probe=k8s.Probe(
                                http_get=k8s.HttpGetAction(path="/", port=k8s.IntOrString.from_string("http")),
                                initial_delay_seconds=10,
                                period_seconds=30,
                                timeout_seconds=5,
                            ),
                            readiness_probe=k8s.Probe(
                                http_get=k8s.HttpGetAction(path="/", port=k8s.IntOrString.from_string("http")),
                                initial_delay_seconds=5,
                                period_seconds=10,
                                timeout_seconds=3,
                            ),
                        )
                    ],
                    volumes=[
                        k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=_NEXT_CONFIG_MAP)),
                        k8s.Volume(name="tmp", empty_dir=k8s.EmptyDirVolumeSource()),
                    ],
                ),
            ),
        ),
    )
    k8s.KubeService(
        scope,
        "candidate-service",
        metadata=k8s.ObjectMeta(name=_NEXT, namespace=NAMESPACE),
        spec=k8s.ServiceSpec(type="ClusterIP", ports=[SERVICE.k8s_service_port()], selector=_NEXT_LABELS),
    )
    # TODO: This Job is not sequenced after the server it configures. Flux applies it together with the
    #   Deployment, and under `Recreate` it can run while the old pod still serves, so it can succeed against
    #   the old database and create nothing. That happened on 2026-12-19: the Job ran 04:06:20-04:06:24, the
    #   new pod started at 04:06:54, and the new database had no caches until the Job was deleted by hand and
    #   recreated. Any database swap or cold start can repeat it. Replace the one-shot Job with a declarative
    #   reconciler of the caches that retries until the server is ready, such as a Crossplane/OpenTofu
    #   `Workspace` over Attic's `/_api/v1/cache-config/<name>` (no Attic provider exists; searched
    #   2026-12-19). The auth token is the open part: Attic accepts only a JWT signed by the server's secret.
    #   Until then, order this Job after the Deployment's readiness.
    k8s.KubeJob(
        scope,
        "candidate-bootstrap",
        metadata=k8s.ObjectMeta(
            name="attic-next-bootstrap",
            namespace=NAMESPACE,
            annotations={"kustomize.toolkit.fluxcd.io/force": "enabled"},
        ),
        spec=k8s.JobSpec(
            backoff_limit=20,
            template=k8s.PodTemplateSpec(
                # The caches live in the server's database, so a new database needs this Job to run again.
                # A Job's template is immutable, so changing this annotation makes Flux recreate the Job
                # (`force: enabled`).
                metadata=k8s.ObjectMeta(annotations={"nix-cache.allegedly.works/bootstrap-database": _CACHE_DATABASE}),
                spec=k8s.PodSpec(
                    service_account_name=_ROTATOR,
                    automount_service_account_token=True,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    restart_policy="OnFailure",
                    security_context=k8s.PodSecurityContext(
                        run_as_non_root=True,
                        run_as_user=65534,
                        seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                    ),
                    containers=[
                        k8s.Container(
                            name="bootstrap",
                            image=_ROTATOR_IMAGE,
                            args=[
                                "bootstrap-caches",
                                "--server=http://attic-next.nix-cache.svc.cluster.local:8080",
                                "--attic-deployment=deploy/attic-next",
                                "--cache=main",
                                "--cache=gaffer",
                                "--public-cache=public",
                                "--keypair-dir=/secrets/cache-keys",
                                # Clients skip pushing paths cache.nixos.org already serves. Changing this
                                # list changes the immutable template, so Flux recreates the Job and it
                                # updates the caches that already exist.
                                "--upstream-cache-key-name=cache.nixos.org-1",
                            ],
                            security_context=k8s.SecurityContext(
                                allow_privilege_escalation=False, capabilities=k8s.Capabilities(drop=["ALL"])
                            ),
                            resources=container_resources(cpu="100m", memory="128Mi", memory_limit="256Mi"),
                            env=[public_web_pki.SSL_CERT_FILE],
                            volume_mounts=[
                                k8s.VolumeMount(name="cache-keys", mount_path="/secrets/cache-keys", read_only=True),
                                public_web_pki.VOLUME_MOUNT,
                            ],
                        )
                    ],
                    volumes=[
                        public_web_pki.VOLUME,
                        k8s.Volume(
                            name="cache-keys",
                            secret=k8s.SecretVolumeSource(
                                secret_name="attic-cache-keys",
                                items=[k8s.KeyToPath(key=name, path=name) for name in ("main", "gaffer", "public")],
                            ),
                        ),
                    ],
                ),
            ),
        ),
    )


def _rotation(scope: Construct) -> None:
    # Flux owns the Secret's identity; only the rotator owns its data. Omitting
    # data and using Merge preserve rotator-owned fields on Flux reconciles.
    for construct_id, token in (
        ("ci-writer-token", ci_token.WRITER),
        ("ci-reader-token", ci_token.READER),
        ("gaffer-ci-writer-token", ci_token.GAFFER_WRITER),
    ):
        k8s.KubeSecret(
            scope,
            construct_id,
            metadata=k8s.ObjectMeta(
                name=token.name, namespace=token.namespace, annotations={"kustomize.toolkit.fluxcd.io/ssa": "Merge"}
            ),
            type="Opaque",
        )
    notification_role = ClusterRole(
        scope,
        "ci-token-notification",
        metadata=ApiObjectMetadata(name="attic-github-secrets-notification"),
        rules=[
            ClusterRolePolicyRule(
                endpoints=[api_resource.named_resource("opentofu.upbound.io", "workspaces", workspace.NAME)],
                verbs=["get", "patch"],
            )
        ],
    )
    notification_role.bind(
        ServiceAccount.from_service_account_name(scope, "notification-identity", _ROTATOR, namespace_name=NAMESPACE)
    )
    k8s.KubeServiceAccount(
        scope, external_creds.READER_NAME, metadata=k8s.ObjectMeta(name=external_creds.READER_NAME, namespace=NAMESPACE)
    )
    # The rotator's GitHub PAT, copied from the canonical external-creds source
    # (external_creds.py approves nix-cache as a consumer).
    ExternalSecret(
        scope,
        "github-pat",
        metadata=ApiObjectMetadata(name=_GITHUB_PAT.name, namespace=NAMESPACE),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[remote_data("github-agentydragon-2", "token")],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
        template=ExternalSecretSpecTargetTemplate(type="Opaque"),
    )
    k8s.KubeServiceAccount(
        scope,
        "rotator",
        metadata=k8s.ObjectMeta(
            name=_ROTATOR,
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Runs the Attic JWT rotation CronJobs. RBAC is `pods/exec` scoped to the nix-cache namespace so"
                    " the rotator can `kubectl exec deploy/attic-next -- atticadm make-token …` without ever holding the"
                    " HS256 signing secret."
                )
            },
        ),
        image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
    )
    k8s.KubeRole(
        scope,
        "rotator-role",
        metadata=k8s.ObjectMeta(name=_ROTATOR, namespace=NAMESPACE),
        rules=[
            # `kubectl exec` requires get on pods (to resolve the deployment to a Pod name) plus
            # create on pods/exec (to open the exec stream).
            k8s.PolicyRule(api_groups=[""], resources=["pods"], verbs=["get", "list"]),
            k8s.PolicyRule(api_groups=[""], resources=["pods/exec"], verbs=["create"]),
            k8s.PolicyRule(
                api_groups=[""],
                resources=["secrets"],
                resource_names=[ci_token.GAFFER_WRITER.name, ci_token.READER.name, ci_token.WRITER.name],
                verbs=["get", "patch"],
            ),
            # Resolving the deployment to a pod first reads the Deployment.
            k8s.PolicyRule(api_groups=["apps"], resources=["deployments"], verbs=["get"]),
        ],
    )
    k8s.KubeRoleBinding(
        scope,
        "rotator-binding",
        metadata=k8s.ObjectMeta(name=_ROTATOR, namespace=NAMESPACE),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name=_ROTATOR),
        subjects=[k8s.Subject(kind="ServiceAccount", name=_ROTATOR, namespace=NAMESPACE)],
    )
    k8s.KubeCronJob(
        scope,
        "rotation",
        metadata=k8s.ObjectMeta(
            name="attic-jwt-rotation",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Rotates all Attic JWTs (per-host readers, claude-web reader, ducktape CI reader and writer, and"
                    " gaffer CI writer"
                    " tokens) defined in rotators.yaml. Hourly cron; per-token freshness check skips entries with"
                    " >24h remaining, so a real mint runs ~once per token per year. See rotate.py."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="30 * * * *",
            successful_jobs_history_limit=3,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    # A Job whose pod can never start (e.g. it pins a kustomize-hashed ConfigMap
                    # that a newer generation pruned) stays active forever -- history limits and
                    # TTL apply only to finished Jobs. The deadline fails it; the TTL then
                    # garbage-collects it.
                    active_deadline_seconds=1800,
                    ttl_seconds_after_finished=86400,
                    backoff_limit=2,
                    template=k8s.PodTemplateSpec(
                        spec=k8s.PodSpec(
                            service_account_name=_ROTATOR,
                            # The rotator runs `kubectl exec` against the active server with this token.
                            automount_service_account_token=True,
                            restart_policy="OnFailure",
                            volumes=[
                                public_web_pki.VOLUME,
                                k8s.Volume(
                                    name="rotators-config",
                                    config_map=k8s.ConfigMapVolumeSource(name=_ROTATORS_CONFIG_MAP),
                                ),
                            ],
                            security_context=k8s.PodSecurityContext(
                                run_as_non_root=True,
                                run_as_user=65534,
                                seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                            ),
                            containers=[
                                k8s.Container(
                                    name="rotate",
                                    image=_ROTATOR_IMAGE,
                                    args=["rotate", "--config", "/config/rotators.yaml"],
                                    env=[_GITHUB_PAT.key("token").env_var("GIT_TOKEN"), public_web_pki.SSL_CERT_FILE],
                                    security_context=k8s.SecurityContext(
                                        allow_privilege_escalation=False, capabilities=k8s.Capabilities(drop=["ALL"])
                                    ),
                                    volume_mounts=[
                                        k8s.VolumeMount(name="rotators-config", mount_path="/config", read_only=True),
                                        public_web_pki.VOLUME_MOUNT,
                                    ],
                                    resources=container_resources(cpu="100m", memory="256Mi", memory_limit="512Mi"),
                                )
                            ],
                        )
                    ),
                )
            ),
        ),
    )


def _cache_bucket(scope: Construct) -> s3.PrivateBucket:
    """The SSD-tier bucket and key that hold Attic's chunks (agentydragon/ducktape#26402).

    `replication` is `001`, the cluster default, written out so the bucket does not depend on that
    default. `quota` is 100Gi: the cache held 47-82 GiB over the 14 days to 2026-12-19 (the 7-day
    retention in `server-local.toml` bounds growth). Each volume has two copies on two of the three
    SSD servers, so a full bucket can put 100 GiB on one server, and `ovh-ns104952`'s SSD pool had
    150 GiB free then. A runaway cache stops at the quota instead of filling that pool."""
    return s3.PrivateBucket(
        scope,
        "cache-bucket",
        name=NAME,
        tenant=NAMESPACE,
        adopt_existing=False,
        description="Attic NAR chunks on the SeaweedFS SSD tier.",
        placement=BucketSpecPlacement(disk_type="ssd", replication="001"),
        quota=BucketSpecQuota(size=BucketSpecQuotaSize.from_string("100Gi")),
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.AUTO)
    postgres = _database(chart)
    _service(chart)
    _rotation(chart)
    _server(chart, postgres, storage=_cache_bucket(chart))
    return chart
