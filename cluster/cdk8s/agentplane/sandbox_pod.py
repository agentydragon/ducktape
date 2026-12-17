"""Pod shapes for the runner and command boxes.

Runner Pods and command boxes use the egress sidecar and proxy environment; the sidecar presents the
Pod's SVID to the proxy. Neither template exposes
credentials to its workload containers.

The recipe speaks core Pod types (`cdk8s_plus_34.k8s`); `render_pod_template` turns them into the
Kubernetes JSON a template holds.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ConfigMap, Role, RolePolicyRule, k8s
from constructs import Construct

from agentplane.egress import sidecar_config
from agentplane.egress.sidecar.config_pb2 import PlatformRoutes, Proxy, ProxyTransport, Settings, WorkloadRoute
from agentplane.env.config import CA_BUNDLE, JAVA_TRUST_STORE
from cluster.cdk8s.agentplane import egress, telemetry
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.kubernetes_grants import RoleBindingGrant, RoleRef
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.forgejo_registry import image_automation, pull_credentials
from cluster.cdk8s.settings_file import PodWiring, SettingsFile

_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
_EGRESS_SIDECAR_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-egress-sidecar"
# The egress sidecar comes from GitLab; workload images still come from either registry.
PULL_SECRETS = (pull_credentials.SECRET_NAME, image_automation.GITLAB_PULL_SECRET)
SIDECAR_LISTEN_PORT = 3128
# The sidecar's settings file: a ConfigMap per Pod template, mounted on the sidecar alone.
SIDECAR_SETTINGS_VOLUME_NAME = "egress-sidecar-settings"
_SIDECAR_SETTINGS_PATH = "/etc/agentplane-egress-sidecar/settings.yaml"
# Shared by a workload's egress-ca volumeMount and the pod-level volume -- Kubernetes matches the
# two by this name.
EGRESS_CA_VOLUME_NAME = "egress-ca"
_MITM_PROXY_URL = f"http://127.0.0.1:{SIDECAR_LISTEN_PORT}"
_NO_PROXY_HOSTS = "127.0.0.1,localhost"
_CA_BUNDLE_PATH = str(CA_BUNDLE)
# Shared Java trust store; Bazel's embedded JDK reads it only when told to.
_JAVA_TRUST_STORE_PATH = JAVA_TRUST_STORE
# Configuration files for the box's tools, one key each, mounted file by file.
TOOL_CONFIG_MAP_NAME = "sandbox-tool-config"
TOOL_CONFIG_READER_ROLE_NAME = "agentplane-sandbox-tool-config-reader"
# The grant catalog entry and the PolicySet that let a Sandbox read the tool config.
TOOL_CONFIG_GRANT = "sandbox-tool-config"
_TOOL_CONFIG_VOLUME_NAME = "tool-config"
_BAZELRC_KEY = "bazel.bazelrc"
PROXY_VAR_NAMES = ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy")
NO_PROXY_VAR_NAMES = ("NO_PROXY", "no_proxy")
CA_BUNDLE_VAR_NAMES = ("SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "REQUESTS_CA_BUNDLE")


def proxy_environment() -> list[k8s.EnvVar]:
    """Proxy routing and certificate trust for a workload that has no platform config mount."""
    return [
        *(k8s.EnvVar(name=name, value=_MITM_PROXY_URL) for name in PROXY_VAR_NAMES),
        *(k8s.EnvVar(name=name, value=_NO_PROXY_HOSTS) for name in NO_PROXY_VAR_NAMES),
        *(k8s.EnvVar(name=name, value=_CA_BUNDLE_PATH) for name in CA_BUNDLE_VAR_NAMES),
    ]


def workload_environment(env: Environment, existing: Sequence[k8s.EnvVar]) -> list[k8s.EnvVar]:
    """Add the deployment's non-secret defaults to one workload container."""
    existing_env_names = {item.name for item in existing}
    conflicting_env_names = existing_env_names & env.sandbox_workload_env.keys()
    if conflicting_env_names:
        names = ", ".join(sorted(conflicting_env_names))
        raise ValueError(f"sandbox workload environment defaults conflict with container env: {names}")
    return [*existing, *(k8s.EnvVar(name=name, value=value) for name, value in env.sandbox_workload_env.items())]


def egress_proxy_mounts() -> list[k8s.VolumeMount]:
    """The interception CA bundle needed to verify proxied requests."""
    return [
        k8s.VolumeMount(
            name=EGRESS_CA_VOLUME_NAME, mount_path=_CA_BUNDLE_PATH, sub_path=egress.CA_BUNDLE_KEY, read_only=True
        )
    ]


def proxy_trust_mounts() -> list[k8s.VolumeMount]:
    """The proxy CA at system and Java trust paths, without the Sandbox API identity."""
    return [
        *egress_proxy_mounts(),
        # System trust also covers tools which do not read CA environment variables.
        k8s.VolumeMount(
            name=EGRESS_CA_VOLUME_NAME,
            mount_path="/etc/ssl/certs/ca-certificates.crt",
            sub_path=egress.CA_BUNDLE_KEY,
            read_only=True,
        ),
        k8s.VolumeMount(
            name=EGRESS_CA_VOLUME_NAME,
            mount_path=_JAVA_TRUST_STORE_PATH,
            sub_path=egress.JAVA_TRUST_STORE_KEY,
            read_only=True,
        ),
    ]


def bazelrc_mount() -> k8s.VolumeMount:
    """Bazel's system rc, for a box that only runs commands. A runner leaves it out: crossing a
    container's memory limit kills every process in it, and a build that did would take the agent's
    harness down with it."""
    return k8s.VolumeMount(
        name=_TOOL_CONFIG_VOLUME_NAME, mount_path="/etc/bazel.bazelrc", sub_path=_BAZELRC_KEY, read_only=True
    )


def add_tool_config(scope: Construct, env: Environment) -> None:
    """Bazel's system rc, which Bazel in a command box reads before its workspace's own.

    Bazel's JVM uses its own trust store, and Bazel scrubs a test's environment. Forward the
    caller's proxy and trust variables when present; command boxes supply proxy routing and trust.
    """
    passthrough = " ".join(f"--test_env={var.name}" for var in proxy_environment())
    tool_config_data = {
        _BAZELRC_KEY: (
            f"startup --host_jvm_args=-Djavax.net.ssl.trustStore={_JAVA_TRUST_STORE_PATH}\ncommon {passthrough}\n"
        )
    }
    tool_config = ConfigMap(
        scope,
        "sandbox-tool-config",
        metadata=ApiObjectMetadata(name=TOOL_CONFIG_MAP_NAME, namespace=env.namespace),
        data=tool_config_data,
    )
    Role(
        scope,
        "sandbox-tool-config-reader-role",
        metadata=ApiObjectMetadata(name=TOOL_CONFIG_READER_ROLE_NAME, namespace=env.namespace),
        rules=[RolePolicyRule(resources=[tool_config], verbs=["get"])],
    )


def tool_config_grant(namespace: str) -> RoleBindingGrant:
    return RoleBindingGrant(namespace=namespace, role_ref=RoleRef(kind="Role", name=TOOL_CONFIG_READER_ROLE_NAME))


def workload_security_context() -> k8s.SecurityContext:
    return k8s.SecurityContext(allow_privilege_escalation=False, capabilities=k8s.Capabilities(drop=["ALL"]))


def add_sidecar_settings(
    scope: Construct,
    env: Environment,
    *,
    name: str,
    platform_routes: PlatformRoutes,
    proxy_transport: ProxyTransport,
    workload_routes: Mapping[str, WorkloadRoute] | None = None,
    listen_address: str | None = None,
) -> SettingsFile:
    """Keep the legacy ConfigMap and return the PostgreSQL-enabled map for new Pods.

    Every Pod of a template gets the same settings file; nothing in it is per Pod.
    """
    settings = Settings(
        idle_timeout_seconds=egress.IDLE_TIMEOUT_SECONDS,
        read_header_timeout_seconds=egress.READ_HEADER_TIMEOUT_SECONDS,
        proxy=Proxy(
            connect_handshake_timeout_seconds=egress.CONNECT_HANDSHAKE_TIMEOUT_SECONDS,
            max_connect_refusal_body_bytes=egress.MAX_CONNECT_REFUSAL_BODY_BYTES,
            address=egress.proxy(env.namespace).authority,
            transport=proxy_transport,
        ),
        listen_address=listen_address or sidecar_config.LISTEN_ADDRESS,
        postgres_listen_address=_postgres_listener_address(listen_address),
        readiness_listen_address=sidecar_config.READINESS_LISTEN_ADDRESS,
        platform_routes=platform_routes,
        workload_routes=workload_routes or {},
    )
    # Keep the old name and content available to existing Pods. An old Sandbox can be restarted
    # from a template that still reads this map, so only newly rendered templates use the suffixed
    # map below. Legacy sidecars also reject server-only routes such as docs.
    legacy_settings = Settings()
    legacy_settings.CopyFrom(settings)
    legacy_settings.ClearField("postgres_listen_address")
    for key, route in settings.workload_routes.items():
        if route.server_only:
            del legacy_settings.workload_routes[key]
    SettingsFile(
        scope,
        f"{name}-settings",
        metadata=ApiObjectMetadata(name=name, namespace=env.namespace),
        content=yaml_config(legacy_settings),
        path=_SIDECAR_SETTINGS_PATH,
    )
    # TODO(SERVICE_SETTINGS_RETHINK): Retire legacy maps after no old Sandbox incarnations can use
    # them; see agentplane/plans/task_dag.md#service_settings_rethink--how-agentplane-services-are-configured.
    return SettingsFile(
        scope,
        f"{name}-postgres-settings",
        metadata=ApiObjectMetadata(name=f"{name}-postgres", namespace=env.namespace),
        content=yaml_config(settings),
        path=_SIDECAR_SETTINGS_PATH,
    )


def _postgres_listener_address(http_proxy_address: str | None) -> str:
    """Use loopback for a Pod workload and the existing relay bind host for VM guests."""
    if http_proxy_address is None:
        return sidecar_config.POSTGRES_LISTEN_ADDRESS
    host, separator, _port = http_proxy_address.rpartition(":")
    if not separator or not host:
        raise ValueError(f"HTTP proxy listen address must end in a port: {http_proxy_address!r}")
    return f"{host}:{sidecar_config.POSTGRES_LISTEN_PORT}"


def _egress_sidecar(
    env: Environment,
    settings: PodWiring,
    resources: k8s.ResourceRequirements,
    *,
    telemetry_enabled: bool,
    restart_policy: str | None = None,
    volume_mounts: Sequence[k8s.VolumeMount] = (),
) -> k8s.Container:
    telemetry_env = (
        [
            k8s.EnvVar(name=name, value=value)
            for name, value in telemetry.service_environment(env.namespace, "agentplane-egress-sidecar").items()
        ]
        if telemetry_enabled
        else []
    )
    return k8s.Container(
        name=sidecar_config.CONTAINER_NAME,
        restart_policy=restart_policy,
        image=f"{_EGRESS_SIDECAR_IMAGE}:{_PLACEHOLDER_TAG}",
        env=[settings.path_env, *telemetry_env],
        security_context=k8s.SecurityContext(
            allow_privilege_escalation=False,
            capabilities=k8s.Capabilities(drop=["ALL"]),
            run_as_user=1000,
            run_as_group=1000,
            run_as_non_root=True,
        ),
        readiness_probe=k8s.Probe(
            http_get=k8s.HttpGetAction(
                path=sidecar_config.READINESS_PATH, port=k8s.IntOrString.from_number(sidecar_config.READINESS_PORT)
            ),
            failure_threshold=1,
            period_seconds=2,
            timeout_seconds=1,
        ),
        resources=resources,
        volume_mounts=[settings.mount, *volume_mounts],
    )


def _egress_volumes(env: Environment) -> list[k8s.Volume]:
    return [
        k8s.Volume(name=EGRESS_CA_VOLUME_NAME, config_map=k8s.ConfigMapVolumeSource(name=env.egress.ca_secret_name)),
        k8s.Volume(name=_TOOL_CONFIG_VOLUME_NAME, config_map=k8s.ConfigMapVolumeSource(name=TOOL_CONFIG_MAP_NAME)),
    ]


def pod_spec(
    env: Environment,
    *,
    workload: k8s.Container,
    additional_workloads: Sequence[k8s.Container] = (),
    init_containers: Sequence[k8s.Container] = (),
    sidecar_settings: SettingsFile,
    node_selector: Mapping[str, str] | None = None,
    workload_volumes: Sequence[k8s.Volume] = (),
    sidecar_resources: k8s.ResourceRequirements | None = None,
    image_pull_secret_names: Sequence[str] = PULL_SECRETS,
    enable_telemetry: bool = False,
    keep_sidecar_until_workload_exit: bool = False,
    sidecar_mounts: Sequence[k8s.VolumeMount] = (),
    security_context: k8s.PodSecurityContext | None = None,
    fs_group_change_policy: str | None = None,
    restart_policy: str = "Always",
) -> k8s.PodSpec:
    """`workload` and additional workloads as uid 1000, with no automatically mounted ServiceAccount
    token (agentplane/action_service/sandbox/README.md).
    The Sandbox controller sets the Sandbox's ServiceAccount. Command boxes use the namespace's
    default ServiceAccount and carry their effective Identity only in their workload registration.
    `additional_workloads` are other workload containers; `init_containers` run to completion before the
    egress sidecar starts. `sidecar_settings` is the sidecar's
    settings file (`add_sidecar_settings`). `workload_volumes`
    are Pod volumes the workload mounts beyond the trust and tool-config
    volumes. `node_selector` is the optional
    placement restriction for this template. A Runner needs its local telemetry relay through its own
    tracing shutdown; `keep_sidecar_until_workload_exit` uses Kubernetes' native sidecar lifecycle.
    A caller-supplied `security_context` carries its own fsGroup policy; `fs_group_change_policy` applies
    to the default context. Stateful Sandbox templates set it, while command boxes leave it unset."""
    settings = _sidecar_wiring(sidecar_settings)
    sidecar = _egress_sidecar(
        env,
        settings,
        _sidecar_resources(sidecar_resources),
        telemetry_enabled=enable_telemetry,
        restart_policy="Always" if keep_sidecar_until_workload_exit else None,
        volume_mounts=sidecar_mounts,
    )
    return k8s.PodSpec(
        # The workload first: with no default-container annotation, the first container is the one
        # `kubectl exec` and the sandbox Actions run a command in.
        containers=[workload, *additional_workloads, *([] if keep_sidecar_until_workload_exit else [sidecar])],
        init_containers=[*init_containers, *([sidecar] if keep_sidecar_until_workload_exit else [])] or None,
        automount_service_account_token=False,
        # Container restarts create a fresh PID namespace for the isolated Codex executor.
        restart_policy=restart_policy,
        image_pull_secrets=_image_pull_secrets(image_pull_secret_names),
        node_selector=dict(node_selector) if node_selector is not None else None,
        # Do not let a runner or command process inspect another container's processes.
        share_process_namespace=False,
        termination_grace_period_seconds=60,
        security_context=security_context or _pod_security_context(fs_group_change_policy),
        volumes=[*_egress_volumes(env), settings.volume, *workload_volumes],
    )


def relay_pod_spec(
    env: Environment,
    *,
    sidecar_settings: SettingsFile,
    sidecar_resources: k8s.ResourceRequirements | None,
    image_pull_secret_names: Sequence[str],
    enable_telemetry: bool,
) -> k8s.PodSpec:
    """The egress sidecar `pod_spec` gives a runner with these arguments, alone, as an ordinary container,
    with its settings volume and pull secret. A VM launcher's relay copies it and its pull secret, and runs
    it as a native sidecar (launcher_relay.py). A core PodTemplate validates as a whole Pod, which a
    runner's own spec is not: the Sandbox controller adds its state and workspace volumes."""
    settings = _sidecar_wiring(sidecar_settings)
    return k8s.PodSpec(
        containers=[
            _egress_sidecar(env, settings, _sidecar_resources(sidecar_resources), telemetry_enabled=enable_telemetry)
        ],
        automount_service_account_token=False,
        image_pull_secrets=_image_pull_secrets(image_pull_secret_names),
        security_context=_pod_security_context(fs_group_change_policy=None),
        volumes=[settings.volume],
    )


def _sidecar_wiring(sidecar_settings: SettingsFile) -> PodWiring:
    return sidecar_settings.pod_wiring(volume_name=SIDECAR_SETTINGS_VOLUME_NAME, env=sidecar_config.CONFIG_FILE_ENV)


def _sidecar_resources(resources: k8s.ResourceRequirements | None) -> k8s.ResourceRequirements:
    return resources or container_resources(cpu="10m", memory="32Mi", cpu_limit="100m", memory_limit="128Mi")


def _pod_security_context(fs_group_change_policy: str | None) -> k8s.PodSecurityContext:
    return k8s.PodSecurityContext(
        run_as_non_root=True,
        run_as_user=1000,
        run_as_group=1000,
        fs_group=1000,
        fs_group_change_policy=fs_group_change_policy,
        seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
    )


def _image_pull_secrets(names: Sequence[str]) -> list[k8s.LocalObjectReference] | None:
    return [k8s.LocalObjectReference(name=name) for name in names] or None


def render_pod_template(labels: Mapping[str, str], spec: k8s.PodSpec) -> dict[str, Any]:
    """`spec` under `labels`, as a PodTemplateSpec's Kubernetes JSON."""
    rendered: dict[str, Any] = k8s.KubePodTemplate.manifest(
        template=k8s.PodTemplateSpec(metadata=k8s.ObjectMeta(labels=dict(labels)), spec=spec)
    )["template"]
    return rendered
