"""Authenticated append-only Restic REST storage for workstation AI session backups."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart, Duration, Size
from cdk8s_plus_34 import (
    ContainerResources,
    ContainerSecurityContextProps,
    Cpu,
    CpuResources,
    Deployment,
    DeploymentStrategy,
    EnvValue,
    ImagePullPolicy,
    MemoryResources,
    PathMapping,
    PersistentVolumeAccessMode,
    PersistentVolumeClaim,
    PodSecurityContextProps,
    Probe,
    Secret,
    Service,
    Volume,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy

from cluster.cdk8s import namespaces, piraeus_storage
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.pod_policy import harden
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy, deny_all_egress
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = NAMESPACE = "session-backup"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}"
REST_SERVER_AUTH_FILE = "cluster/cdk8s/session_backup/rest-server-auth.sops.yaml"
HOSTNAME = "ai-session-backups.allegedly.works"
_HDD_CLAIM = "session-backup-data-hdd"
REST_SERVER_AUTH_SECRET = "session-backup-rest-server-auth"
SERVER = ServiceRef.for_app(namespace=NAMESPACE, name=NAME, port=Port(name="http", number=8000))


def chart(app: App, *, importer: Pods) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.DISABLED)

    hdd_claim = PersistentVolumeClaim(
        chart,
        "hdd-data-claim",
        metadata=ApiObjectMetadata(
            name=_HDD_CLAIM, namespace=NAMESPACE, annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"}
        ),
        access_modes=[PersistentVolumeAccessMode.READ_WRITE_ONCE],
        storage_class_name=piraeus_storage.HDD_REPLICATED,
        storage=Size.gibibytes(100),
    )
    deployment = Deployment(
        chart,
        "rest-server-deployment",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE, labels=SERVER.pods.selector),
        pod_metadata=ApiObjectMetadata(labels=SERVER.pods.selector),
        replicas=1,
        strategy=DeploymentStrategy.recreate(),
        automount_service_account_token=False,
        security_context=PodSecurityContextProps(ensure_non_root=True, user=1000, group=1000, fs_group=1000),
    )
    deployment.add_container(
        name="rest-server",
        # Upstream's multi-architecture 0.15.0 manifest-list digest; keep this critical
        # backup endpoint independent of our Forgejo registry during a Forgejo outage.
        image="docker.io/restic/rest-server:0.15.0@sha256:5922067eb6f1ed8a632bc56101677ab4968a3b88a28806423e95ebb5eeecdebb",
        image_pull_policy=ImagePullPolicy.IF_NOT_PRESENT,
        env_variables={
            "DATA_DIRECTORY": EnvValue.from_value("/data"),
            "PASSWORD_FILE": EnvValue.from_value("/auth/.htpasswd"),
            "OPTIONS": EnvValue.from_value("--append-only --private-repos"),
        },
        ports=[SERVER.container_port()],
        readiness=Probe.from_tcp_socket(port=SERVER.pod_port),
        liveness=Probe.from_tcp_socket(port=SERVER.pod_port, initial_delay_seconds=Duration.seconds(15)),
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(100), limit=Cpu.millis(500)),
            memory=MemoryResources(request=Size.mebibytes(128), limit=Size.mebibytes(512)),
        ),
        security_context=ContainerSecurityContextProps(read_only_root_filesystem=False),
    )
    auth = Secret.from_secret_name(chart, "rest-server-auth-secret", REST_SERVER_AUTH_SECRET)
    auth_volume = Volume.from_secret(
        chart, "rest-server-auth-volume", auth, default_mode=0o440, items={".htpasswd": PathMapping(path=".htpasswd")}
    )
    deployment.containers[0].mount("/auth", auth_volume, read_only=True)
    deployment.containers[0].mount("/data", Volume.from_persistent_volume_claim(chart, "data-volume", hdd_claim))
    harden(deployment)

    Service(
        chart,
        "rest-server-service",
        metadata=ApiObjectMetadata(name=SERVER.name, namespace=NAMESPACE, labels=SERVER.labels),
        selector=deployment,
        ports=[SERVER.service_port()],
    )
    https_route(
        chart,
        "rest-server-route",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        hostnames=[HOSTNAME],
        backend=SERVER,
        hsts=True,
        listener=None,
    )
    NetworkPolicy(
        chart,
        "rest-server-network-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        endpoint_selector=SERVER.pods.selector,
        ingress=[IngressRule.from_gateway(SERVER.pod_port), importer.admit(SERVER.pod_port)],
        egress_deny=deny_all_egress(),
    )

    return chart


def session_backup(chart: Chart, directory: RenderedDirectory, piraeus_cluster: Kustomization) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        timeout="5m",
        depends_on=flux_kustomization_depends_on_many(piraeus_cluster),
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        description=(
            "Authenticated append-only Restic REST endpoint for workstation session backups, "
            "with replicated Piraeus storage."
        ),
    )
