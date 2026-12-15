"""Shared pod components for the monitoring probes."""

from cdk8s_plus_34 import k8s

from cluster.cdk8s.container_resources import container_resources

PORT_NAME = "http"
CONFIG_FILE = "blackbox.yml"
_CONFIG_DIR = "/etc/blackbox_exporter"
IMAGE = (
    "quay.io/prometheus/blackbox-exporter:v0.29.1"
    "@sha256:ea1c7aa3ef3f307cd03e85f34abb604478ccb90b567fc690da0cd9776da76b13"
)


def _health(period: int) -> k8s.Probe:
    return k8s.Probe(
        http_get=k8s.HttpGetAction(path="/-/healthy", port=k8s.IntOrString.from_string(PORT_NAME)),
        period_seconds=period,
    )


def container(*, liveness: bool = False, image_pull_policy: str | None = None) -> k8s.Container:
    return k8s.Container(
        name="blackbox-exporter",
        image=IMAGE,
        image_pull_policy=image_pull_policy,
        args=[f"--config.file={_CONFIG_DIR}/{CONFIG_FILE}"],
        ports=[k8s.ContainerPort(name=PORT_NAME, container_port=9115)],
        liveness_probe=_health(30) if liveness else None,
        readiness_probe=_health(10),
        security_context=k8s.SecurityContext(read_only_root_filesystem=True),
        volume_mounts=[k8s.VolumeMount(name="config", mount_path=_CONFIG_DIR, read_only=True)],
        resources=container_resources(cpu="10m", memory="32Mi", memory_limit="64Mi"),
    )


def config_volume(name: str) -> k8s.Volume:
    return k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=name))
