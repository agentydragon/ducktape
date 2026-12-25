"""Owner-operated Chromium desktops and their durable profiles."""

from cdk8s import ApiObjectMetadata, App, Chart, Duration, Size
from cdk8s_plus_34 import (
    ContainerPort,
    ContainerResources,
    Cpu,
    CpuResources,
    Deployment,
    DeploymentStrategy,
    EnvValue,
    MemoryResources,
    Node,
    NodeLabelQuery,
    PersistentVolumeAccessMode,
    PersistentVolumeClaim,
    PodSecurityContextProps,
    Probe,
    Secret,
    Service,
    ServicePort,
    Volume,
    k8s,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import gateway, namespaces, node_scheduling, piraeus_storage, pod_policy, public_web_pki
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.external_secrets.minted_secret import mint_bearer_secret
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = "attendant"
HOST = "attendant.allegedly.works"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
_OIDC_KEYS = ("ISSUER", "CLIENT_ID", "CLIENT_SECRET", "SESSION_SECRET", "ALLOWED_SUBJECT")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAME, vpa=namespaces.Vpa.RECOMMEND)
    profile = PersistentVolumeClaim(
        chart,
        "profile",
        metadata=ApiObjectMetadata(
            name="profile", namespace=NAME, annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"}
        ),
        access_modes=[PersistentVolumeAccessMode.READ_WRITE_ONCE],
        storage_class_name=piraeus_storage.SSD_REPLICATED,
        storage=Size.gibibytes(2),
    )
    env = {"HOME": EnvValue.from_value("/tmp")}
    for role in ("owner", "blueshield", "myquest", "quest-scheduler"):
        token = SecretRef(namespace=NAME, name=role).key("token")
        mint_bearer_secret(chart, f"{role}-token", target=token, immutable=True)
        env[f"ATTENDANT_{role.upper().replace('-', '_')}_TOKEN"] = token.env_value(chart, f"{role}-ref")

    oidc = SecretRef(namespace=NAME, name="attendant-oidc")
    for key in _OIDC_KEYS:
        var = f"ATTENDANT_{key}"
        env[var] = oidc.key(var).env_value(chart, f"oidc-{key.lower().replace('_', '-')}")
    # OIDC discovery runs on httpx2, which verifies against the system trust store.
    env["SSL_CERT_FILE"] = EnvValue.from_value(public_web_pki.CA_FILE)

    metadata = ApiObjectMetadata(name=NAME, namespace=NAME)
    deployment = Deployment(
        chart,
        "desktop",
        metadata=metadata,
        replicas=1,
        strategy=DeploymentStrategy.recreate(),
        docker_registry_auth=Secret.from_secret_name(chart, "pull-secret", image_automation.GITLAB_PULL_SECRET),
        security_context=PodSecurityContextProps(ensure_non_root=True, user=1000, group=1000, fs_group=1000),
    )
    deployment.scheduling.attract(
        Node.labeled(NodeLabelQuery.in_(node_scheduling.ZONE_LABEL, [node_scheduling.HIL_OVH_ZONE]))
    )
    owner_pods = Pods(namespace=NAME, labels=(("attendant.allegedly.works/owner-auth", "oidc"),))
    for key, value in owner_pods.labels:
        deployment.pod_metadata.add_label(key, value)
    port = 8080
    health = Probe.from_http_get("/healthz", port=port)
    desktop = deployment.add_container(
        name=NAME,
        image=f"{image_automation.GITLAB_REGISTRY}/{NAME}:unset",
        args=[
            "--state-dir",
            "/data/attendant",
            "--host",
            "0.0.0.0",
            "--public-origin",
            f"https://{HOST}",
            "--owner-oidc",
        ],
        env_variables=env,
        ports=[ContainerPort(name="http", number=port)],
        readiness=health,
        liveness=health,
        startup=Probe.from_http_get("/healthz", port=port, period_seconds=Duration.seconds(5), failure_threshold=24),
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(100), limit=Cpu.units(2)),
            memory=MemoryResources(request=Size.mebibytes(512), limit=Size.gibibytes(2)),
        ),
    )
    desktop.mount("/data", Volume.from_persistent_volume_claim(chart, "data", profile))
    desktop.mount("/tmp", Volume.from_empty_dir(chart, "tmp", "tmp"))
    public_web_pki.mount(chart, desktop)
    pod_policy.harden(deployment)
    Service(chart, "service", metadata=metadata, selector=deployment, ports=[ServicePort(name="http", port=port)])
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
    name = "platforms"
    metadata = k8s.ObjectMeta(name=name, namespace=NAME)
    pods = Pods(namespace=NAME, labels=(("app.kubernetes.io/name", name),))
    port = Port(name="http", number=8080)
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
    for role in ("owner", "evaluation"):
        token = SecretRef(namespace=NAME, name=f"{name}-{role}").key("token")
        mint_bearer_secret(chart, f"{name}-{role}", target=token, immutable=True)
        env.append(token.env_var(f"ATTENDANT_{role.upper()}_TOKEN"))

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
            "--profile",
            "primary",
            "--profile",
            "alternate",
            "--connections",
            "/providers/connections.json",
        ],
        env=env,
        ports=[k8s.ContainerPort(name=port.name, container_port=port.number)],
        readiness_probe=k8s.Probe(http_get=health),
        startup_probe=k8s.Probe(http_get=health, period_seconds=5, failure_threshold=24),
        resources=container_resources(cpu="250m", cpu_limit="2", memory="1Gi", memory_limit="3Gi"),
        security_context=k8s.SecurityContext(read_only_root_filesystem=True),
        volume_mounts=[
            public_web_pki.VOLUME_MOUNT,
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
        containers=[runtime],
        volumes=[
            public_web_pki.VOLUME,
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
