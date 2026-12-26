"""Owner-operated Chromium desktops and their durable profiles."""

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import PersistentVolumeAccessMode, PersistentVolumeClaim, k8s
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy
from pydantic import AnyHttpUrl
from python.runfiles import Runfiles

from attendant.config import Config, ConnectionConfig, ProfileConfig, ProviderConfig
from cluster.cdk8s import gateway, namespaces, node_scheduling, piraeus_storage, pod_policy, public_web_pki
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.dashboard.endpoint import SERVICE as DASHBOARD
from cluster.cdk8s.external_secrets.minted_secret import mint_bearer_secret
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.reflector import mirror_annotations
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = "attendant"
HOST = "attendant.allegedly.works"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
SERVICE = ServiceRef.for_app(namespace=NAME, name="platforms", port=Port(name="http", number=8080))
BILLING_SECRET = "platforms-billing"
BILLING = ServiceRef(name="billing", pods=SERVICE.pods, port=Port(name="billing", number=8081))
_NGINX = "mirror.gcr.io/nginxinc/nginx-unprivileged:1.31-alpine@sha256:c3bcf3d1a53a027bfa515b9fe4fbbe7bf6b791476a5af853de439ad494b145bd"
_CONFIG = Config(
    # TODO: Rename alternate to openai-alt and, if primary stays Anthropic-only, primary to anthropic.
    # Migrate the extension's stored name along with the directory. Moving just the files breaks enrollment.
    profiles={
        "primary": ProfileConfig(),
        "openai-main": ProfileConfig(),
        "alternate": ProfileConfig(),
        "thrive": ProfileConfig(),
    },
    providers={
        "openai": ProviderConfig(
            module=Path("/providers/openai.js"),
            url=AnyHttpUrl("https://platform.openai.com/settings/organization/billing/overview"),
            login_url=AnyHttpUrl("https://platform.openai.com/login"),
            api_base=AnyHttpUrl("https://api.openai.com/"),
        ),
        "chatgpt": ProviderConfig(
            module=Path("/providers/chatgpt.js"),
            url=AnyHttpUrl("https://chatgpt.com/"),
            api_base=AnyHttpUrl("https://chatgpt.com/"),
        ),
        "thrive": ProviderConfig(
            module=Path("/providers/thrive.js"),
            url=AnyHttpUrl("https://thrivemarket.com/account/orders"),
            login_url=AnyHttpUrl("https://thrivemarket.com/login"),
            api_base=AnyHttpUrl("https://thrivemarket.com/"),
        ),
        "anthropic": ProviderConfig(
            module=Path("/providers/anthropic.js"),
            url=AnyHttpUrl("https://platform.claude.com/settings/billing"),
            login_url=AnyHttpUrl("https://platform.claude.com/"),
            api_base=AnyHttpUrl("https://platform.claude.com/"),
        ),
    },
    connections={
        # Allow the first interactive sign-in before opening a managed tab.
        "openai": ConnectionConfig(provider="openai", profile="openai-main", enabled=False),
        "chatgpt": ConnectionConfig(provider="chatgpt", profile="openai-main", enabled=False, allow_query=True),
        "thrive": ConnectionConfig(provider="thrive", profile="thrive", enabled=False, allow_query=True),
        "openai-alt": ConnectionConfig(provider="openai", profile="alternate"),
        "anthropic": ConnectionConfig(provider="anthropic", profile="primary"),
    },
)
_OIDC_KEYS = ("ISSUER", "CLIENT_ID", "CLIENT_SECRET", "SESSION_SECRET", "ALLOWED_SUBJECT")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAME, vpa=namespaces.Vpa.RECOMMEND)
    oidc = SecretRef(namespace=NAME, name="attendant-oidc")
    metadata = ApiObjectMetadata(name=NAME, namespace=NAME)
    owner = _platforms(chart, oidc)
    k8s.KubeService(
        chart,
        "owner-service",
        metadata=k8s.ObjectMeta(name=owner.name, namespace=NAME),
        spec=k8s.ServiceSpec(selector=owner.pods.selector, ports=[owner.port.k8s_service_port()]),
    )
    gateway.https_route(
        chart,
        "owner-route",
        metadata=metadata,
        hostnames=[HOST],
        backend=owner,
        paths=["/", "/main.js", "/main.css", "/auth/login", "/auth/callback", "/auth/logout", "/auth/signed-out"],
        path_prefix="/owner",
    )
    # Vite splits the dashboard into fingerprinted JS and CSS chunks.
    gateway.https_route(
        chart,
        "owner-chunks",
        metadata=ApiObjectMetadata(name="owner-chunks", namespace=NAME),
        hostnames=[HOST],
        backend=owner,
        path_prefix="/chunks",
    )
    return chart


def _platforms(chart: Chart, oidc: SecretRef) -> ServiceRef:
    """Expose only pods configured for owner login to the dashboard gateway."""
    name = SERVICE.name
    metadata = k8s.ObjectMeta(name=name, namespace=NAME)
    pods = SERVICE.pods
    port = SERVICE.port
    # Keep the Deployment selector stable. Only the new revision can serve the public route.
    owner_pods = Pods(namespace=NAME, labels=(*pods.labels, ("attendant.allegedly.works/owner-auth", "platforms")))
    profiles = PersistentVolumeClaim(
        chart,
        "platforms-profiles",
        metadata=ApiObjectMetadata(
            name=name, namespace=NAME, annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"}
        ),
        access_modes=[PersistentVolumeAccessMode.READ_WRITE_ONCE],
        storage_class_name=piraeus_storage.SSD_REPLICATED,
        storage=Size.gibibytes(4),
    )
    env = [public_web_pki.SSL_CERT_FILE]
    for key in _OIDC_KEYS:
        var = f"ATTENDANT_{key}"
        env.append(oidc.key(var).env_var(var))
    token_args: list[str] = []
    tokens: list[k8s.VolumeProjection] = []
    for role in ("owner", "fetch"):
        token = SecretRef(namespace=NAME, name=f"{name}-{role}").key("token")
        mint_bearer_secret(chart, f"{name}-{role}", target=token, immutable=True)
        tokens.append(
            k8s.VolumeProjection(
                secret=k8s.SecretProjection(name=token.secret.name, items=[k8s.KeyToPath(key=token.key, path=role)])
            )
        )
        token_args.extend([f"--{role}-token-file", f"/tokens/{role}"])

    billing = SecretRef(namespace=NAME, name=BILLING_SECRET).key("token")
    mint_bearer_secret(
        chart,
        "billing",
        target=billing,
        immutable=True,
        target_annotations=mirror_annotations([DASHBOARD.pods.namespace]),
    )
    source = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s"
    config = k8s.KubeConfigMap(
        chart,
        "config",
        metadata=metadata,
        data={
            "attendant.yaml": yaml_config(_CONFIG),
            "nginx.conf.template": (source / "attendant-nginx.conf.template").read_text(),
            "nginx.sh": (source / "attendant-nginx.sh").read_text(),
        },
    )
    config_mount = k8s.VolumeMount(name="config", mount_path="/config", read_only=True)
    proxy = k8s.Container(
        name="billing",
        image=_NGINX,
        command=["/bin/sh", "/config/nginx.sh"],
        ports=[BILLING.port.k8s_container_port()],
        env=[
            billing.env_var("BILLING_TOKEN"),
            SecretRef(namespace=NAME, name=f"{name}-fetch").key("token").env_var("FETCH_TOKEN"),
        ],
        readiness_probe=k8s.Probe(tcp_socket=k8s.TcpSocketAction(port=k8s.IntOrString.from_number(BILLING.pod_port))),
        resources=container_resources(cpu="10m", memory="16Mi", memory_limit="64Mi"),
        security_context=k8s.SecurityContext(read_only_root_filesystem=True),
        volume_mounts=[config_mount, k8s.VolumeMount(name="nginx-tmp", mount_path="/tmp")],
    )
    k8s.KubeService(
        chart,
        "billing-service",
        metadata=k8s.ObjectMeta(name=BILLING.name, namespace=NAME),
        spec=k8s.ServiceSpec(selector=BILLING.pods.selector, ports=[BILLING.port.k8s_service_port()]),
    )

    health = k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_string(port.name))
    runtime = k8s.Container(
        name=name,
        image=f"{image_automation.GITLAB_REGISTRY}/attendant-runtime:unset",
        # The rules_py launcher creates its venv beside the runfiles. Only the
        # symlinks and the venv need to be writable, not the image.
        command=[
            "/bin/bash",
            "-c",
            """\
set -eu
shopt -s dotglob
RUNFILES_DIR=$(mktemp -d)
export RUNFILES_DIR
ln -s /attendant/service_image_bin.runfiles/* "$RUNFILES_DIR/"
exec /attendant/service_image_bin "$@"
""",
            "attendant",
        ],
        args=[
            # RuntimeDefault blocks nested namespaces even inside a pod user namespace.
            "--no-sandbox",
            "--owner-origin",
            f"https://{HOST}",
            "--state-dir",
            "/data/profiles",
            "--host",
            "0.0.0.0",
            "--config",
            "/config/attendant.yaml",
            *token_args,
        ],
        env=env,
        ports=[k8s.ContainerPort(name=port.name, container_port=port.number)],
        readiness_probe=k8s.Probe(http_get=health),
        startup_probe=k8s.Probe(http_get=health, period_seconds=5, failure_threshold=24),
        resources=container_resources(cpu="250m", cpu_limit="2", memory="2Gi", memory_limit="4Gi"),
        security_context=k8s.SecurityContext(read_only_root_filesystem=True),
        volume_mounts=[
            public_web_pki.VOLUME_MOUNT,
            config_mount,
            k8s.VolumeMount(name="tokens", mount_path="/tokens", read_only=True),
            k8s.VolumeMount(name="profiles", mount_path="/data"),
            k8s.VolumeMount(name="providers", mount_path="/providers", read_only=True),
            k8s.VolumeMount(name="tmp", mount_path="/tmp"),
        ],
    )
    pod = k8s.PodSpec(
        automount_service_account_token=False,
        host_users=False,
        # Let the pod init process reap orphaned browser subprocesses.
        share_process_namespace=True,
        node_selector={node_scheduling.ZONE_LABEL: node_scheduling.HIL_OVH_ZONE},
        image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
        security_context=k8s.PodSecurityContext(
            run_as_non_root=True, run_as_user=1000, run_as_group=1000, fs_group=1000
        ),
        containers=[runtime, proxy],
        volumes=[
            public_web_pki.VOLUME,
            k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=config.name)),
            k8s.Volume(name="tokens", projected=k8s.ProjectedVolumeSource(sources=tokens)),
            k8s.Volume(name="nginx-tmp", empty_dir=k8s.EmptyDirVolumeSource(medium="Memory")),
            k8s.Volume(
                name="profiles", persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(claim_name=profiles.name)
            ),
            k8s.Volume(
                name="providers",
                image=k8s.ImageVolumeSource(
                    reference=f"{image_automation.GITLAB_REGISTRY}/attendant-providers:unset",
                    pull_policy="IfNotPresent",
                ),
            ),
            k8s.Volume(name="tmp", empty_dir=k8s.EmptyDirVolumeSource()),
        ],
    )
    deployment = k8s.KubeDeployment(
        chart,
        name,
        metadata=metadata,
        spec=k8s.DeploymentSpec(
            replicas=1,
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=pods.selector),
            template=k8s.PodTemplateSpec(metadata=k8s.ObjectMeta(labels=owner_pods.selector), spec=pod),
        ),
    )
    pod_policy.harden(deployment)
    k8s.KubeService(
        chart,
        "platforms-service",
        metadata=metadata,
        spec=k8s.ServiceSpec(selector=pods.selector, ports=[port.k8s_service_port()]),
    )
    return ServiceRef(name="owner", pods=owner_pods, port=port)


def attendant(
    chart: Chart, directory: RenderedDirectory, secret_stores: Kustomization, storage: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        description="Owner-operated Chrome desktop with a persistent profile.",
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux_kustomization_depends_on_many(secret_stores, storage),
    )
