"""claude-session-sync: a replicated web Deployment plus a single credential-owning control Deployment, its
CNPG database, the control PVC holding the OAuth credential, pull credentials and egress policies.

The credential is minted by `pair` inside the running container, not provisioned here
(devinfra/claude/session_export/docs/deploy.md): the Deployment starts unpaired and waits.

The one hand-written file is the `PINS_DIR` Component, which the kustomization includes across the roots: its
image-automation marker overrides this chart's placeholder image tag (cluster/cdk8s/AGENTS.md § the `:tag`
Setters marker).
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from cnpg_cluster_crds.io.cnpg.postgresql import ClusterSpecPostgresql
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import (
    cilium,
    disruption_budget,
    namespaces,
    node_scheduling,
    piraeus_storage,
    pod_policy,
    public_web_pki,
)
from cluster.cdk8s.cnpg import backup, cluster
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import VPA_UPDATE_MODE_LABEL, Vpa, VpaProfile
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, IngressRule, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.volume_claim import volume_claim
from cluster.cdk8s.vpa_policy import (
    VPA_RESOURCE_POLICY_ANNOTATION,
    ContainerPolicy,
    ControlledValues,
    resource_policy_annotation,
)
from devinfra.claude.session_export.settings import ControlSettings, WebSettings
from util.settings_contract import env_name

NAME = "claude-session-sync"
NAMESPACE = "claude-session-sync"
OUTPUT_DIR = f"{GENERATED_ROOT}/claude-session-sync"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/claude-session-sync-image-pins"
DATABASE = cluster.PostgresRef.generated(name="claude-session-sync-db", namespace=NAMESPACE)
# The tag comes from the Component in PINS_DIR.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/claude-session-sync:unset"
# tf/gitops/sso-providers/provider_claude_session_sync.tf spells the same origin as its redirect URI.
HOSTNAME = "claude-session-sync.allegedly.works"
# Reflected from the authentik namespace; its keys are the OIDC environment variables of `WebSettings`.
_OIDC = SecretRef(namespace=NAMESPACE, name="claude-session-sync-oidc")
_OIDC_FIELDS = ("oidc_issuer", "oidc_client_id", "oidc_client_secret", "oidc_session_secret", "oidc_allowed_subject")
_DATA_CLAIM = "claude-session-sync-state"
_DATA_DIR = "/data"
_CREDENTIALS_FILE = f"{_DATA_DIR}/credentials.json"
_CONTROL_NAME = f"{NAME}-control"  # the control Pods' label value and container name
# The hosts the OAuth token is refreshed at and the sessions API is read from.
_ANTHROPIC_HOSTS = ("api.anthropic.com", "platform.claude.com")
_UID = 1000
WEB_SERVICE = ServiceRef(
    name=NAME,
    port=Port(name="http", number=8080),
    pods=Pods(namespace=NAMESPACE, labels=(("app.kubernetes.io/name", NAME), ("app.kubernetes.io/component", "web"))),
)
CONTROL_SERVICE = ServiceRef(
    name="control",
    port=Port(name="http", number=8080),
    pods=Pods(
        namespace=NAMESPACE,
        labels=(("app.kubernetes.io/name", _CONTROL_NAME), ("app.kubernetes.io/component", "control")),
    ),
)


def _database(chart: Chart) -> None:
    cluster.cluster(
        chart,
        "database",
        ref=DATABASE,
        annotations={
            "description": (
                "Events of every Claude Code cloud session, mirrored by claude-session-sync. Once the sessions "
                "age out of Anthropic's API this may be the only copy."
            )
        },
        # Both PostgreSQL instances use single-copy local HDD volumes.
        profile=cluster.OVH_PIRAEUS_HDD,
        size="40Gi",
        resize_in_use_volumes=False,
        instances=2,
        initdb=cluster.same_owner_initdb("claude_sessions"),
        wal_archive=True,
        # Most of this Cluster's WAL is full-page images of the append-only events table.
        postgresql=ClusterSpecPostgresql(parameters={"wal_compression": "lz4"}),
    )
    cluster.goldilocks_cnpg_access(chart, namespace=DATABASE.namespace)
    # Every base backup holds the whole session history, so weekly loses nothing; WAL covers the days between.
    backup.CnpgBackup(chart, "db-backup", ref=DATABASE, retention="30d", cadence=backup.Cadence.WEEKLY)


def _data_claim(chart: Chart) -> None:
    # The OAuth credential the sync refreshes in place. Refresh tokens rotate, so this Deployment is the
    # credential's one owner (Recreate strategy, one replica); losing the file means pairing again.
    # One small file: two DRBD copies, following the Pod onto its node.
    volume_claim(
        chart, "data", name=_DATA_CLAIM, namespace=NAMESPACE, storage_class=piraeus_storage.SSD_REPLICATED, size="64Mi"
    )


def _healthz(service: ServiceRef, *, initial_delay_seconds: int, period_seconds: int) -> k8s.Probe:
    return k8s.Probe(
        http_get=k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_number(service.pod_port)),
        initial_delay_seconds=initial_delay_seconds,
        period_seconds=period_seconds,
    )


def _deployment(
    chart: Chart,
    *,
    workload_id: str,
    container: str,
    selector_labels: dict[str, str] | None = None,
    args: list[str],
    env: list[k8s.EnvVar],
    service: ServiceRef,
    replicas: int,
    strategy: str,
    description: str,
    vpa_mode: Vpa,
    topology_spread_constraints: list[k8s.TopologySpreadConstraint] | None = None,
    volumes: list[k8s.Volume] | None = None,
    volume_mounts: list[k8s.VolumeMount] | None = None,
    tolerate_control_plane: bool = False,
) -> None:
    labels = service.pods.selector
    deployment = k8s.KubeDeployment(
        chart,
        workload_id,
        metadata=k8s.ObjectMeta(
            name=service.name,
            namespace=NAMESPACE,
            labels=labels,
            annotations={
                "description": description,
                VPA_UPDATE_MODE_LABEL: vpa_mode,
                VPA_RESOURCE_POLICY_ANNOTATION: resource_policy_annotation(
                    ContainerPolicy.cpu_and_memory_requests_only(container),
                    ContainerPolicy(controlled_values=ControlledValues.REQUESTS_ONLY, mode="Off"),
                ),
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=replicas,
            selector=k8s.LabelSelector(match_labels=selector_labels or labels),
            strategy=k8s.DeploymentStrategy(type=strategy),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=labels),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    security_context=k8s.PodSecurityContext(
                        run_as_non_root=True, run_as_user=_UID, run_as_group=_UID, fs_group=_UID
                    ),
                    containers=[
                        k8s.Container(
                            name=container,
                            image=_IMAGE,
                            args=args,
                            ports=[service.k8s_container_port()],
                            env=env,
                            readiness_probe=_healthz(service, initial_delay_seconds=5, period_seconds=10),
                            liveness_probe=_healthz(service, initial_delay_seconds=30, period_seconds=20),
                            # A page of 500 events, three sessions at once; one event alone reaches 10 MB.
                            resources=container_resources(cpu="50m", memory="256Mi", memory_limit="1Gi"),
                            # The aspect py_binary launcher materializes its venv under the image runfiles
                            # directory at startup, so the root filesystem stays writable.
                            security_context=k8s.SecurityContext(read_only_root_filesystem=False),
                            volume_mounts=volume_mounts,
                        )
                    ],
                    volumes=volumes,
                    topology_spread_constraints=topology_spread_constraints,
                ),
            ),
        ),
    )
    pod_policy.harden(deployment)
    # The descheduler evicts a pod on a contended worker roughly every 15 minutes
    # (cluster/cdk8s/cli_proxy_api/cli_proxy_api.py); the credential owner is allowed control planes as overflow.
    pod_policy.place(deployment, node_scheduling.HIL_OVH, tolerate_control_plane=tolerate_control_plane)


def _web_deployment(chart: Chart) -> None:
    _deployment(
        chart,
        workload_id="web-deployment",
        container=NAME,
        selector_labels={"app.kubernetes.io/name": NAME},  # preserve the existing Deployment's immutable selector
        args=["web"],
        service=WEB_SERVICE,
        replicas=2,
        strategy="RollingUpdate",
        # EventSource reconnects can replay the durable journal on either replica.
        vpa_mode=Vpa.AUTO,
        topology_spread_constraints=[node_scheduling.hostname_spread(WEB_SERVICE.pods.selector)],
        description="Serves the owner-authenticated Claude session page and proxies controls to the credential owner.",
        env=[
            DATABASE.app_secret.key("uri").env_var(env_name(WebSettings, "database_url")),
            k8s.EnvVar(name=env_name(WebSettings, "public_base_url"), value=f"https://{HOSTNAME}"),
            k8s.EnvVar(name=env_name(WebSettings, "control_base_url"), value=CONTROL_SERVICE.url),
            k8s.EnvVar(name=env_name(WebSettings, "port"), value=str(WEB_SERVICE.pod_port)),
            *(_OIDC.key(env_name(WebSettings, field)).env_var(env_name(WebSettings, field)) for field in _OIDC_FIELDS),
            # OIDC discovery runs on httpx2, which verifies against the system trust store.
            public_web_pki.SSL_CERT_FILE,
        ],
        volumes=[public_web_pki.VOLUME],
        volume_mounts=[public_web_pki.VOLUME_MOUNT],
    )


def _web_disruption_budget(chart: Chart) -> None:
    disruption_budget.add_disruption_budget(chart, "web-disruption-budget", name=NAME, pods=WEB_SERVICE.pods)


def _control_deployment(chart: Chart) -> None:
    _deployment(
        chart,
        workload_id="control-deployment",
        container=_CONTROL_NAME,
        args=["control"],
        service=CONTROL_SERVICE,
        replicas=1,
        strategy="Recreate",
        vpa_mode=Vpa.INITIAL,
        description="Owns the rotating Claude OAuth credential, pairing flow, polling cycle, and live API streams.",
        env=[
            DATABASE.app_secret.key("uri").env_var(env_name(ControlSettings, "database_url")),
            k8s.EnvVar(name=env_name(ControlSettings, "credentials_file"), value=_CREDENTIALS_FILE),
            k8s.EnvVar(name=env_name(ControlSettings, "port"), value=str(CONTROL_SERVICE.pod_port)),
        ],
        volumes=[
            k8s.Volume(
                name="data", persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(claim_name=_DATA_CLAIM)
            )
        ],
        volume_mounts=[k8s.VolumeMount(name="data", mount_path=_DATA_DIR)],
        tolerate_control_plane=True,
    )


def _service_and_route(chart: Chart) -> None:
    for construct_id, service in (("web-service", WEB_SERVICE), ("control-service", CONTROL_SERVICE)):
        k8s.KubeService(
            chart,
            construct_id,
            metadata=k8s.ObjectMeta(name=service.name, namespace=NAMESPACE),
            spec=k8s.ServiceSpec(selector=service.pods.selector, ports=[service.k8s_service_port()], type="ClusterIP"),
        )
    https_route(
        chart,
        "route",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        hostnames=[HOSTNAME],
        backend=WEB_SERVICE,
        hsts=False,
        listener=None,
    )


def _network_policies(chart: Chart) -> None:
    NetworkPolicy(
        chart,
        "web-network-policy",
        metadata=ApiObjectMetadata(
            name="web",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "The Gateway may reach the page. Web Pods may reach Authentik, the database, and the private "
                    "control Service."
                )
            },
        ),
        endpoint_selector=WEB_SERVICE.pods.cilium,
        ingress=[IngressRule.from_gateway(WEB_SERVICE.pod_port)],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            # auth.allegedly.works resolves to the Gateway's node addresses, which an FQDN rule cannot select.
            cilium.egress_via_gateway("auth.allegedly.works"),
            DATABASE.rw.k8s_egress(same_namespace=True),
            CONTROL_SERVICE.egress(),
        ],
    )
    NetworkPolicy(
        chart,
        "control-network-policy",
        metadata=ApiObjectMetadata(
            name="control",
            namespace=NAMESPACE,
            annotations={
                "description": "Only web Pods may call the single Claude credential and sync control process."
            },
        ),
        endpoint_selector=CONTROL_SERVICE.pods.cilium,
        ingress=[WEB_SERVICE.pods.admit(CONTROL_SERVICE.pod_port)],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            EgressRule.to_fqdns(*_ANTHROPIC_HOSTS),
            DATABASE.rw.k8s_egress(same_namespace=True),
        ],
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        # Opt in the app Deployments at admission. An eviction would interrupt a token refresh.
        vpa=VpaProfile.requests_only(Vpa.RECOMMEND),
        labels={"name": NAMESPACE},
    )
    _database(chart)
    _data_claim(chart)
    _web_deployment(chart)
    _web_disruption_budget(chart)
    _control_deployment(chart)
    _service_and_route(chart)
    _network_policies(chart)
    return chart


def claude_session_sync(
    flux_chart: Chart,
    directory: RenderedDirectory,
    cnpg_operator: Kustomization,
    external_secrets_operator: Kustomization,
    seaweedfs_operator: Kustomization,
) -> Kustomization:
    return flux_kustomization(
        flux_chart,
        NAME,
        directory,
        description="Mirror of every Claude Code cloud session's events into a CNPG database, and its pairing page.",
        timeout="10m",
        # Owns the database and the credential volume.
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(cnpg_operator, external_secrets_operator, seaweedfs_operator),
    )
