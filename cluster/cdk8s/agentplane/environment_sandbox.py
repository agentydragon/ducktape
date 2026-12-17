"""The runner's boxes, behind the egress path every agentplane box shares (sandbox_pod.py): the
runner template (agentplane/environments), which adds the harness runner and a state
volume, and the fence its Pods share. Each deployment names and images its own Pod execution
environments: a `EnvironmentSandboxTemplate` takes the template name it offers and the image it runs, and
a deployment adds as many as it offers (staging one, on the ducktape tools image; the k3s fixture one,
on an image of its own). Every one of them shares this module's fence, which selects Pods by label.

A runner template names no ServiceAccount, and the environment creates none for it. The Sandbox
controller runs each Pod as the namespace's default account with token automount disabled, so a
template cannot give a Sandbox a ServiceAccount identity; its explicit projected volumes are the
workload's credentials.

The templates' container images carry the same `unset` placeholder tag as the app's Deployment:
kustomize's `images:` transformer patches by image name across every resource in the Kustomization,
so image-pins/ covers them too.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

from agentplane_m_environmenttemplate_crds.works.allegedly.m.agentplane import (
    EnvironmentTemplate,
    EnvironmentTemplateSpec,
    EnvironmentTemplateSpecForProvider,
    EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ConfigMap, k8s
from constructs import Construct

from agentplane.egress import sidecar_config
from agentplane.egress.platform_routes import PLATFORM_ROUTES_LISTEN_ADDRESS
from agentplane.egress.sidecar.config_pb2 import ProxyAuth, ProxyTransport
from agentplane.env import config_pb2
from agentplane.env.config import CONFIG_FILE, LAUNCH_FILE

# Aliased: the Environment Runtime's schema module is also `config_pb2`.
from agentplane.net.peertls import config_pb2 as peertls_config
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.sandboxes.runtimeconfig.model_catalog import WORKSPACE_ROOT
from agentplane.session_instructions.platform_instructions import SessionRuntime
from cluster.cdk8s import cilium, piraeus_storage
from cluster.cdk8s.agentplane import (
    egress,
    environment_service,
    environment_vm,
    history_service,
    llm_ingress,
    platform_routes,
    sandbox_pod,
    telemetry,
    template_storage,
    workload_routes,
)
from cluster.cdk8s.agentplane.codex_config import CodexConfigValue, codex_config
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.platform_instructions import agent_cli_environment, platform_instructions, service_urls
from cluster.cdk8s.config_format import compact_json_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy, isolate_ingress
from cluster.cdk8s.service_ref import Pods
from cluster.cdk8s.settings_file import SettingsFile

# The Pod name label selects every Environment Runtime workload for the network fence.
NAME = "environment-tools"
_POD_LABEL_NAME = "agentplane-environment-runtime"
_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
_LABELS = {"app.kubernetes.io/name": _POD_LABEL_NAME}
ENVIRONMENT_RUNTIME_LABELS = {**_LABELS, **telemetry.EMITTER_ENVIRONMENT_RUNTIME_CLASS_LABELS}
ENVIRONMENT_RUNTIME_SERVICE_PORT = 9090
_ENVIRONMENT_RUNTIME_TLS_PATH = "/run/agentplane/environment-runtime-tls"
# Shared by the Runner configuration, its container volumeMount, and the
# template's state volume -- all three must name the same volume.
# The environment disk image's `bin/` (//agentplane/env/images:disk_image): Environment Runtime,
# Runtime, Execution Service and `agentplane`, mounted read-only the way the VM guest mounts its
# erofs. Runtime is Pod PID 1; the Execution Service companion gets a separate PID namespace.
_ENVIRONMENT_VOLUME_NAME = "environment"
_ENVIRONMENT_DIR = "/run/agentplane/environment"
_ENVIRONMENT_RUNTIME_BINARY = f"{_ENVIRONMENT_DIR}/bin/agentplane-environment-runtime"
_EXECUTION_SERVICE_BINARY = f"{_ENVIRONMENT_DIR}/bin/agentplane-execution-service"
_STATE_DIR = "/state"
_WORKSPACE_DIR = WORKSPACE_ROOT
# Agent homes and scratch (task checkouts, caches, Bazel output bases) grow to tens of GiB, too much
# for node-local ephemeral storage, so both live on the workspace claim. Harness state stays under
# `/state` (`CODEX_HOME`, per-Session `CLAUDE_CONFIG_DIR`).
_HOME_DIR = f"{_WORKSPACE_DIR}/.home"
_SCRATCH_DIR = f"{_WORKSPACE_DIR}/.tmp"
_SCRATCH_ENV = {"HOME": _HOME_DIR, "TMPDIR": _SCRATCH_DIR}
# `/tmp` holds only what ignores `TMPDIR` (Codex app-server sockets, JVM perf data).
_TMP_VOLUME_NAME = "tmp"
_TMP_DIR = "/tmp"
_EXECUTOR_VOLUME_NAME = "codex-executor"
_EXECUTOR_DIR = "/run/agentplane/executor"
_EXECUTOR_SOCKET = f"{_EXECUTOR_DIR}/control.sock"
_EXECUTOR_URL = "ws://127.0.0.1:4501"
_EXECUTOR_HEALTH_PORT = 4502
_EXECUTOR_CONTAINER_NAME = "codex-executor"
_CONFIG_VOLUME = "environment-runtime-config"
# Harness clients require an API-key environment value, but the exact-origin SVID route strips
# Authorization before the destination sees it.
_SVID_ROUTE_AUTH_VALUE = "unused"


def _empty_dir(size_limit: str) -> k8s.EmptyDirVolumeSource:
    """Exceeding `size_limit` evicts the Pod, so the bound must sit well above observed use."""
    return k8s.EmptyDirVolumeSource(size_limit=k8s.Quantity.from_string(size_limit))


def _scratch_environment() -> list[k8s.EnvVar]:
    return [k8s.EnvVar(name=name, value=value) for name, value in _SCRATCH_ENV.items()]


@dataclass(frozen=True)
class KeyFile:
    """One Secret a runner's workload containers read as a file: the Secret to project, where to mount
    it, the key's file there, and the environment variable naming that file for the runner and for the
    harness children it spawns. A deployment's caller supplies these (staging's BuildBuddy key is one);
    the template never names a credential itself, and never projects one into the egress sidecar, which
    holds a Session's own bearers."""

    secret_name: str
    mount_path: str
    file_name: str
    env_var: str

    @property
    def path(self) -> str:
        return f"{self.mount_path}/{self.file_name}"

    def volume(self) -> k8s.Volume:
        return k8s.Volume(
            name=self.secret_name,
            # 0440: readable through the workload's fsGroup, never world-readable.
            secret=k8s.SecretVolumeSource(secret_name=self.secret_name, default_mode=288),
        )

    def mount(self) -> k8s.VolumeMount:
        return k8s.VolumeMount(name=self.secret_name, mount_path=self.mount_path, read_only=True)

    def env(self) -> k8s.EnvVar:
        return k8s.EnvVar(name=self.env_var, value=self.path)


def pods(namespace: str) -> Pods:
    """Every runner Pod in one environment's namespace, whichever template it was stamped from."""
    return Pods(namespace=namespace, labels=tuple(_LABELS.items()))


class EnvironmentSandboxTemplate(Construct):
    """One Pod execution environment: the runner Pod and storage wiring, as template `name`, on
    image `image`. `key_files` are the caller's Secrets to project into its workload containers; the
    egress sidecar holds a Session's bearers and gets none of them. Isolated Codex execution adds a
    companion container with its own PID namespace. A deployment adds one of these per execution
    environment it offers, and names it in the launch presets its app config publishes."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        name: str,
        image: str,
        key_files: Sequence[KeyFile] = (),
        storage_class: str = piraeus_storage.HDD_LOCAL,
        environment_runtime_resources: k8s.ResourceRequirements | None = None,
        executor_resources: k8s.ResourceRequirements | None = None,
        sidecar_resources: k8s.ResourceRequirements | None = None,
        image_pull_secret_names: Sequence[str] = sandbox_pod.PULL_SECRETS,
        trust_mounts: Sequence[k8s.VolumeMount] | None = None,
        session_reconcile_concurrency: int | None = None,
        codex_readiness: config_pb2.CodexReadiness | None = None,
        codex_config_values: Mapping[str, CodexConfigValue],
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        self.name = name
        self.image = image
        self.key_files = tuple(key_files)
        self.config_map_name = f"{name}-config"
        self.storage_class = storage_class
        self.environment_runtime_resources = environment_runtime_resources
        self.executor_resources = executor_resources
        self.sidecar_resources = sidecar_resources
        self.image_pull_secret_names = image_pull_secret_names
        self.trust_mounts = trust_mounts if trust_mounts is not None else sandbox_pod.proxy_trust_mounts()
        self.session_reconcile_concurrency = session_reconcile_concurrency
        self.codex_readiness = codex_readiness
        self.codex_config_values = codex_config_values
        self.agent_cli_env = agent_cli_environment(service_urls(env))
        if not env.isolated_codex_executor and executor_resources is not None:
            raise ValueError("executor_resources cannot be set when isolated Codex execution is disabled")
        self.sidecar_settings = self._add_sidecar_settings(name=f"{name}-egress-sidecar")
        self.spec = self._add_environment_template()

    def _execution_mounts(self) -> list[k8s.VolumeMount]:
        return [
            k8s.VolumeMount(name=template_storage.STATE, mount_path=_STATE_DIR),
            k8s.VolumeMount(name=template_storage.WORKSPACE, mount_path=_WORKSPACE_DIR),
            k8s.VolumeMount(name=_ENVIRONMENT_VOLUME_NAME, mount_path=_ENVIRONMENT_DIR, read_only=True),
            *self.trust_mounts,
        ]

    def _isolated_executor_mounts(self) -> list[k8s.VolumeMount]:
        return [
            k8s.VolumeMount(name=_TMP_VOLUME_NAME, mount_path=_TMP_DIR),
            k8s.VolumeMount(name=_EXECUTOR_VOLUME_NAME, mount_path=_EXECUTOR_DIR),
        ]

    def _executor_container(self) -> k8s.Container:
        health_get = k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_number(_EXECUTOR_HEALTH_PORT))
        # Restarting this container ends every native session and process in the Sandbox. Under node-wide CPU
        # starvation one 2 s probe miss is normal, so require three consecutive misses (~15 s) before restarting.
        liveness_probe = k8s.Probe(
            http_get=health_get, initial_delay_seconds=5, period_seconds=5, timeout_seconds=2, failure_threshold=3
        )
        # Readiness can check immediately without restarting a container that is still starting.
        readiness_probe = k8s.Probe(http_get=health_get, period_seconds=2, timeout_seconds=2, failure_threshold=1)
        return k8s.Container(
            name=_EXECUTOR_CONTAINER_NAME,
            image=f"{self.image}:{_PLACEHOLDER_TAG}",
            command=[_EXECUTION_SERVICE_BINARY],
            args=[
                "companion",
                "--socket",
                _EXECUTOR_SOCKET,
                "--listen",
                _EXECUTOR_URL,
                "--health-listen",
                f":{_EXECUTOR_HEALTH_PORT}",
                "--binary",
                _EXECUTION_SERVICE_BINARY,
            ],
            working_dir=_STATE_DIR,
            security_context=sandbox_pod.workload_security_context(),
            env=sandbox_pod.workload_environment(
                self.env,
                [*_scratch_environment(), *sandbox_pod.proxy_environment(), *(key.env() for key in self.key_files)],
            ),
            resources=self.executor_resources
            or container_resources(
                cpu="250m", memory="1Gi", cpu_limit="2", memory_limit="8Gi", ephemeral_storage="2Gi"
            ),
            liveness_probe=liveness_probe,
            readiness_probe=readiness_probe,
            volume_mounts=[
                *self._execution_mounts(),
                *self._isolated_executor_mounts(),
                *(key.mount() for key in self.key_files),
            ],
        )

    def _environment_runtime_container(self) -> k8s.Container:
        # Images own PATH and inherited defaults; templates explicitly choose HOME.
        # Both Pod and VM configurations use the same explicit inheritance/override contract.
        harness_env = list(
            dict.fromkeys(
                [
                    "PATH",
                    *self.env.sandbox_workload_env,
                    *(var.name for var in sandbox_pod.proxy_environment()),
                    *self.agent_cli_env,
                    *(key.env_var for key in self.key_files),
                ]
            )
        )
        llm_url = llm_ingress.proxied_url(self.env.namespace)
        config = config_pb2.Configuration(
            version=3,
            session_reconcile_concurrency=self.session_reconcile_concurrency,
            codex_readiness=self.codex_readiness,
            state_dir=_STATE_DIR,
            initialization_cwd=_STATE_DIR,
            control=config_pb2.EnvironmentRuntimeControl(
                listen_address=f"0.0.0.0:{ENVIRONMENT_RUNTIME_SERVICE_PORT}",
                security=peertls_config.Security(
                    mode="mtls",
                    tls=peertls_config.TLS(
                        cert_file=f"{_ENVIRONMENT_RUNTIME_TLS_PATH}/tls.crt",
                        key_file=f"{_ENVIRONMENT_RUNTIME_TLS_PATH}/tls.key",
                        ca_file=f"{_ENVIRONMENT_RUNTIME_TLS_PATH}/ca.crt",
                        # The workload CA alone; it verifies the Gateway's client SVID.
                        client_ca_file=str(sidecar_config.RUNNER_WORKLOAD_TRUST_FILE),
                    ),
                ),
            ),
            ingress=config_pb2.Endpoint(
                target=history_service.service(self.env.namespace).authority,
                svid=config_pb2.SVIDEndpoint(
                    server_uri=HISTORY_SERVICE_URI, proxy_address=f"127.0.0.1:{sandbox_pod.SIDECAR_LISTEN_PORT}"
                ),
            ),
            model_config_target=PLATFORM_ROUTES_LISTEN_ADDRESS,
            platform_instructions=platform_instructions(self.env, session_runtime=SessionRuntime.NATIVE_HARNESS),
            harness_environment=config_pb2.EnvironmentVariables(
                inherit=tuple(dict.fromkeys((*self.env.harness_inherited_env, *harness_env))), values=_SCRATCH_ENV
            ),
            claude=config_pb2.Harness(binary="/bin/claude", base_url=llm_url, token_env="ANTHROPIC_AUTH_TOKEN"),
            codex=codex_config(binary="/bin/codex", llm_url=llm_url, config=self.codex_config_values),
            environment=config_pb2.Environment(
                supervision="pid1",
                executor=config_pb2.Executor(
                    shell=config_pb2.ExecutorShell(name="bash", path="/bin/bash"),
                    url=_EXECUTOR_URL,
                    owner=config_pb2.ExecutorOwner(kind="companion", socket=_EXECUTOR_SOCKET),
                    implementation="native",
                    placement="direct",
                )
                if self.env.isolated_codex_executor
                else None,
            ),
        )
        ConfigMap(
            self,
            "environment-runtime-config",
            metadata=ApiObjectMetadata(name=self.config_map_name, namespace=self.env.namespace),
            data={"environment-runtime.json": compact_json_config(config)},
        )
        return k8s.Container(
            name="environment-runtime",
            image=f"{self.image}:{_PLACEHOLDER_TAG}",
            command=[_ENVIRONMENT_RUNTIME_BINARY],
            args=["--config", CONFIG_FILE, "--launch-file", LAUNCH_FILE],
            # The runner works in absolute paths. This is for a command exec'd in: the sandbox
            # Actions' `runner` boxes start there unless the caller names a directory.
            working_dir=_STATE_DIR,
            security_context=sandbox_pod.workload_security_context(),
            env=sandbox_pod.workload_environment(
                self.env,
                [
                    # For commands exec'd into this container; harnesses get theirs from the config above.
                    *_scratch_environment(),
                    *(
                        k8s.EnvVar(name=key, value=value)
                        for key, value in telemetry.service_environment(
                            self.env.namespace,
                            "agentplane-environment-runtime",
                            endpoint=platform_routes.listener_url(),
                        ).items()
                    ),
                    *(key.env() for key in self.key_files),
                    # On the container and not just on the harness children the runner spawns.
                    *sandbox_pod.proxy_environment(),
                    *(k8s.EnvVar(name=name, value=value) for name, value in self.agent_cli_env.items()),
                    # Harnesses require these API-key variables, but the sidecar's exact-origin
                    # SVID route strips Authorization before the LLM ingress receives the request.
                    k8s.EnvVar(name="ANTHROPIC_AUTH_TOKEN", value=_SVID_ROUTE_AUTH_VALUE),
                    k8s.EnvVar(name="OPENAI_API_KEY", value=_SVID_ROUTE_AUTH_VALUE),
                ],
            ),
            resources=self.environment_runtime_resources
            or container_resources(cpu="50m", memory="256Mi", cpu_limit="1", memory_limit="2Gi"),
            ports=[k8s.ContainerPort(name="env-runtime", container_port=ENVIRONMENT_RUNTIME_SERVICE_PORT)],
            volume_mounts=[
                *self._execution_mounts(),
                k8s.VolumeMount(
                    name=_CONFIG_VOLUME, mount_path=CONFIG_FILE, sub_path="environment-runtime.json", read_only=True
                ),
                *(self._isolated_executor_mounts() if self.env.isolated_codex_executor else []),
                *(key.mount() for key in self.key_files),
            ],
        )

    def add_launcher_relay_template(self, *, name: str) -> str:
        """This template's egress sidecar and pull secret as core PodTemplate `name`, which a VM launcher's
        relay copies at admission (launcher_relay.py)."""
        return k8s.KubePodTemplate(
            self,
            "launcher-relay-template",
            metadata=k8s.ObjectMeta(name=name, namespace=self.env.namespace),
            template=k8s.PodTemplateSpec(
                spec=sandbox_pod.relay_pod_spec(
                    self.env,
                    sidecar_settings=self.sidecar_settings,
                    sidecar_resources=self.sidecar_resources,
                    image_pull_secret_names=self.image_pull_secret_names,
                    # As the runner's own sidecar (_add_environment_template).
                    enable_telemetry=True,
                )
            ),
        ).name

    def add_launcher_relay_settings(self, *, name: str) -> str:
        """The sidecar settings of a VM launcher's relay, as ConfigMap `name`: this template's own, but
        listening on every interface, because the guest is outside the Pod's loopback."""
        return self._add_sidecar_settings(name=name, listen_host="0.0.0.0").config_map.name

    def _add_sidecar_settings(self, *, name: str, listen_host: str | None = None) -> SettingsFile:
        bind_host = listen_host or "127.0.0.1"
        return sandbox_pod.add_sidecar_settings(
            self,
            self.env,
            name=name,
            platform_routes=platform_routes.listener(
                *platform_routes.runner_routes(self.env.namespace), listen_host=bind_host
            ),
            workload_routes=workload_routes.sidecar_routes(self.env.namespace),
            listen_address=(f"{bind_host}:{sandbox_pod.SIDECAR_LISTEN_PORT}" if listen_host is not None else None),
            proxy_transport=ProxyTransport(
                mode="tls",
                ca_file=str(sidecar_config.RUNNER_WORKLOAD_TRUST_FILE),
                auth=ProxyAuth(
                    mode="spiffe",
                    cert_file=str(Path(sidecar_config.RUNNER_TLS_MOUNT_PATH) / "tls.crt"),
                    key_file=str(Path(sidecar_config.RUNNER_TLS_MOUNT_PATH) / "tls.key"),
                ),
            ),
        )

    def _scratch_directories_container(self) -> k8s.Container:
        # The workload claim exists before the Pod; HOME and TMPDIR must exist before any process uses them.
        return k8s.Container(
            name="scratch-directories",
            image=f"{self.image}:{_PLACEHOLDER_TAG}",
            command=["/bin/mkdir", "-p", *_SCRATCH_ENV.values()],
            security_context=sandbox_pod.workload_security_context(),
            resources=container_resources(cpu="10m", memory="16Mi", cpu_limit="100m", memory_limit="64Mi"),
            volume_mounts=[k8s.VolumeMount(name=template_storage.WORKSPACE, mount_path=_WORKSPACE_DIR)],
        )

    def _add_environment_template(self) -> EnvironmentTemplateSpecForProvider:
        pod = sandbox_pod.render_pod_template(
            ENVIRONMENT_RUNTIME_LABELS,
            sandbox_pod.pod_spec(
                self.env,
                init_containers=[self._scratch_directories_container()],
                workload=self._environment_runtime_container(),
                sidecar_settings=self.sidecar_settings,
                additional_workloads=([self._executor_container()] if self.env.isolated_codex_executor else []),
                # Let LINSTOR's storage-pool topology place the strict-local HDD claims.
                workload_volumes=[
                    k8s.Volume(
                        name=_ENVIRONMENT_VOLUME_NAME,
                        image=k8s.ImageVolumeSource(
                            reference=environment_vm.RUNNER_DISK_IMAGE, pull_policy="IfNotPresent"
                        ),
                    ),
                    k8s.Volume(name=_CONFIG_VOLUME, config_map=k8s.ConfigMapVolumeSource(name=self.config_map_name)),
                    *(
                        [
                            k8s.Volume(name=_TMP_VOLUME_NAME, empty_dir=_empty_dir("2Gi")),
                            k8s.Volume(name=_EXECUTOR_VOLUME_NAME, empty_dir=_empty_dir("1Gi")),
                        ]
                        if self.env.isolated_codex_executor
                        else []
                    ),
                    *(key.volume() for key in self.key_files),
                ],
                sidecar_resources=self.sidecar_resources,
                image_pull_secret_names=self.image_pull_secret_names,
                enable_telemetry=True,
                keep_sidecar_until_workload_exit=True,
                fs_group_change_policy="OnRootMismatch",
            ),
        )
        spec = EnvironmentTemplateSpecForProvider(
            pod=pod,
            state_volume=template_storage.state_volume(self.storage_class),
            workspace_volume=template_storage.workspace_volume(
                self.storage_class,
                EnvironmentTemplateSpecForProviderWorkspaceVolumeLayoutType.DIRECTORY_TREE,
                size=self.env.workspace_claim_size,
            ),
        )
        EnvironmentTemplate(
            self,
            "environmenttemplate",
            metadata=ApiObjectMetadata(name=self.name, namespace=self.env.namespace),
            spec=EnvironmentTemplateSpec(for_provider=spec),
        )
        return spec

    def add_platform_resources(self, scope: Construct) -> None:
        """Add the network and platform-route fences for every environment runtime Pod."""
        namespace = self.env.namespace
        proxy_egress = [cilium.dns_egress(), egress.proxy(namespace).egress()]
        NetworkPolicy(
            scope,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=pods(namespace).selector,
            ingress=isolate_ingress(),
            egress=proxy_egress,
        )
        platform_routes.PlatformRouteFences(scope, "platform-routes", namespace=namespace, clients=pods(namespace))
        NetworkPolicy(
            scope,
            "environment-runtime-listener",
            metadata=ApiObjectMetadata(name=f"{NAME}-listener", namespace=namespace),
            endpoint_selector=pods(namespace).selector,
            ingress=[environment_service.environments_service(namespace).pods.admit(ENVIRONMENT_RUNTIME_SERVICE_PORT)],
        )
