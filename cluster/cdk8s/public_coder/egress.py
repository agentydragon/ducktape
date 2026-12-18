"""The parked OpenClaw app's Agentplane egress relay.

Only the relay holds the workload SVID. Credential values stay in the gateway's
isolated namespace; the app receives canonical placeholders under its existing env names.
Nothing on the gateway side (Identity, PolicySet, PolicyBinding, copied credentials) is
rendered for it; resuming needs them first (cluster/parked/public-coder-agent/README.md).
"""

from pathlib import Path

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import k8s
from constructs import Construct
from google.protobuf.duration_pb2 import Duration

from agentplane.egress import sidecar_config
from agentplane.egress.sidecar.config_pb2 import Proxy, ProxyAuth, ProxyTransport, Settings
from cluster.cdk8s.agentplane import egress, platform_routes
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.settings_file import PodWiring, SettingsFile

NAMESPACE = "public-coder-agent"
LABELS = {"app.kubernetes.io/name": NAMESPACE}
SERVICE_ACCOUNT = "openclaw"
GATEWAY = egress.proxy("agentplane-staging")
GITHUB_CREDENTIAL = "github-pat"
CLICKHOUSE_CREDENTIAL = "public-coder-clickhouse"
AIQUOTA_CREDENTIAL = "aiquota-read"
BRAVE_CREDENTIAL = "brave-search"
MATRIX_CREDENTIAL = "public-coder-matrix"
# The standing registration's Secret (cluster/cdk8s/haku/ui_egress.py declares Haku's), named after
# the Deployment. Nothing declares this one while the app is parked: reviving it needs that
# registration and `public-coder-agent` in staging's `{external,standing}_workload_namespaces` first.
SVID_SECRET = "svid-public-coder-agent"
SVID_VOLUME = "agentplane-svid"
_SVID_DIR = Path("/var/run/agentplane-svid")
_TRUST_VOLUME = "agentplane-egress-ca"
_TRUST_DIR = Path("/etc/agentplane-egress-ca")
SIDECAR_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-egress-sidecar"
_SETTINGS_CONFIG_MAP = "openclaw-egress-sidecar"
_SETTINGS_VOLUME = "egress-sidecar-settings"
_SETTINGS_PATH = "/etc/agentplane-egress-sidecar/settings.yaml"


def add_relay_settings(scope: Construct) -> PodWiring:
    """The relay's settings ConfigMap, and what the Pod needs to mount it."""
    settings = Settings(
        idle_timeout=Duration(seconds=egress.IDLE_TIMEOUT_SECONDS),
        read_header_timeout=Duration(seconds=egress.READ_HEADER_TIMEOUT_SECONDS),
        proxy=Proxy(
            connect_handshake_timeout=Duration(seconds=egress.CONNECT_HANDSHAKE_TIMEOUT_SECONDS),
            max_connect_refusal_body_bytes=egress.MAX_CONNECT_REFUSAL_BODY_BYTES,
            address=GATEWAY.authority,
            transport=ProxyTransport(
                ca_file=str(_TRUST_DIR / egress.CA_BUNDLE_KEY),
                auth=ProxyAuth(cert_file=str(_SVID_DIR / "tls.crt"), key_file=str(_SVID_DIR / "tls.key")),
            ),
        ),
        platform_routes=platform_routes.listener(platform_routes.egress_rules(GATEWAY.pods.namespace)),
        listen_address=sidecar_config.LISTEN_ADDRESS,
        readiness_listen_address=sidecar_config.READINESS_LISTEN_ADDRESS,
    )
    return SettingsFile(
        scope,
        "egress-sidecar-settings",
        metadata=ApiObjectMetadata(name=_SETTINGS_CONFIG_MAP, namespace=NAMESPACE),
        content=yaml_config(settings),
        path=_SETTINGS_PATH,
    ).pod_wiring(volume_name=_SETTINGS_VOLUME, env=sidecar_config.CONFIG_FILE_ENV)


def relay_container(settings: PodWiring) -> k8s.Container:
    return k8s.Container(
        name="egress-sidecar",
        image=f"{SIDECAR_IMAGE}:unset",
        env=[settings.path_env],
        security_context=k8s.SecurityContext(
            run_as_non_root=True,
            run_as_user=1000,
            allow_privilege_escalation=False,
            capabilities=k8s.Capabilities(drop=["ALL"]),
        ),
        resources=container_resources(cpu="10m", memory="32Mi", memory_limit="128Mi"),
        readiness_probe=k8s.Probe(
            http_get=k8s.HttpGetAction(
                path=sidecar_config.READINESS_PATH, port=k8s.IntOrString.from_number(sidecar_config.READINESS_PORT)
            ),
            period_seconds=2,
            timeout_seconds=1,
            failure_threshold=1,
        ),
        volume_mounts=[
            k8s.VolumeMount(name=SVID_VOLUME, mount_path=str(_SVID_DIR), read_only=True),
            k8s.VolumeMount(name=_TRUST_VOLUME, mount_path=str(_TRUST_DIR), read_only=True),
            settings.mount,
        ],
    )


def relay_volumes() -> list[k8s.Volume]:
    return [
        k8s.Volume(name=SVID_VOLUME, secret=k8s.SecretVolumeSource(secret_name=SVID_SECRET, default_mode=0o440)),
        k8s.Volume(name=_TRUST_VOLUME, config_map=k8s.ConfigMapVolumeSource(name=egress.STAGING_CA_BUNDLE_NAME)),
    ]
