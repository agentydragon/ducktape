"""Runtime configuration shared by KubeVirt and Firecracker guests."""

from __future__ import annotations

from collections.abc import Mapping

from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.env import config_pb2
from agentplane.env.config import CA_BUNDLE, JAVA_TRUST_STORE

# Aliased: the Environment Runtime's schema module is also `config_pb2`.
from agentplane.net.peertls import config_pb2 as peertls_config
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.session_instructions.platform_instructions import SessionRuntime
from cluster.cdk8s.agentplane import history_service, llm_ingress, platform_routes, sandbox_pod, telemetry
from cluster.cdk8s.agentplane.codex_config import CodexConfigValue, codex_config
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.guest_contract import GuestContract
from cluster.cdk8s.agentplane.platform_instructions import agent_cli_environment, platform_instructions, service_urls
from cluster.cdk8s.config_format import compact_json_config

_ENVIRONMENT_RUNTIME_PORT = 9090


def guest_config_data(
    env: Environment,
    *,
    gateway: str,
    guest_contract: GuestContract,
    workload_api_socket: str | None = None,
    session_reconcile_concurrency: int | None = None,
    codex_readiness: config_pb2.CodexReadiness | None = None,
    codex_config_values: Mapping[str, CodexConfigValue],
) -> dict[str, str]:
    resources = env.vm_resources
    if resources is None:
        raise ValueError("VM Sandboxes require vm_resources")
    namespace = env.namespace
    disks = guest_contract["disks"]
    state = guest_contract["state"] if "state" in guest_contract else disks["state"]
    runtime_volume = guest_contract["runtime_volume"] if "runtime_volume" in guest_contract else disks["runtime_volume"]
    runtime_tls = guest_contract["environment_runtime_tls"]
    runtime_trust = guest_contract["environment_runtime_trust"]
    files = guest_contract["files"]

    def guest_address(port: int) -> str:
        return f"{gateway}:{port}"

    proxy = f"http://{guest_address(sandbox_pod.SIDECAR_LISTEN_PORT)}"
    no_proxy = f"127.0.0.1,localhost,{gateway}"
    network = {
        **dict.fromkeys(sandbox_pod.PROXY_VAR_NAMES, proxy),
        **dict.fromkeys(sandbox_pod.NO_PROXY_VAR_NAMES, no_proxy),
        **dict.fromkeys((*sandbox_pod.CA_BUNDLE_VAR_NAMES, "NIX_SSL_CERT_FILE", "PIP_CERT"), str(CA_BUNDLE)),
    }
    llm_url = llm_ingress.proxied_url(namespace)
    config = config_pb2.Configuration(
        version=3,
        session_reconcile_concurrency=session_reconcile_concurrency,
        codex_readiness=codex_readiness,
        state_dir=state["mount"],
        runtime_dir=runtime_volume["mount"],
        workspace_root=disks["workspace"]["mount"],
        initialization_cwd=disks["workspace"]["mount"],
        control=config_pb2.EnvironmentRuntimeControl(
            listen_address=f"0.0.0.0:{_ENVIRONMENT_RUNTIME_PORT}",
            security=peertls_config.Security(
                mtls=peertls_config.TLS(workload_api_socket=workload_api_socket)
                if workload_api_socket
                else peertls_config.TLS(
                    cert_file=f"{runtime_tls['runtime_path']}/tls.crt",
                    key_file=f"{runtime_tls['runtime_path']}/tls.key",
                    ca_file=f"{runtime_trust['mount']}/{runtime_trust['key']}",
                    client_ca_file=(
                        f"{guest_contract['environment_runtime_workload_trust']['mount']}/"
                        f"{guest_contract['environment_runtime_workload_trust']['key']}"
                    ),
                )
            ),
        ),
        ingress=config_pb2.Endpoint(
            target=history_service.service(namespace).authority,
            svid=config_pb2.SVIDEndpoint(
                server_uri=HISTORY_SERVICE_URI, proxy_address=guest_address(sandbox_pod.SIDECAR_LISTEN_PORT)
            ),
        ),
        model_config_target=guest_address(PLATFORM_ROUTES_PORT),
        platform_instructions=platform_instructions(
            env, session_runtime=SessionRuntime.NATIVE_HARNESS, egress_host=gateway
        ),
        environment_runtime_environment=config_pb2.EnvironmentVariables(values=network),
        harness_environment=config_pb2.EnvironmentVariables(
            values={
                **network,
                **env.sandbox_workload_env,
                **agent_cli_environment(service_urls(env, egress_host=gateway)),
                "HOME": f"{state['mount']}/home",
                "USER": "agent",
                "LOGNAME": "agent",
                "PATH": f"/run/current-system/sw/bin:{disks['runtime']['mount']}/bin",
                "TZDIR": "/usr/share/zoneinfo",
                "JAVA_TOOL_OPTIONS": f"-Djavax.net.ssl.trustStore={JAVA_TRUST_STORE} -Djavax.net.ssl.trustStoreType=PKCS12",
            }
        ),
        claude=config_pb2.Harness(
            binary="/run/current-system/sw/bin/claude", base_url=llm_url, token_env="ANTHROPIC_AUTH_TOKEN"
        ),
        codex=codex_config(binary="/run/current-system/sw/bin/codex", llm_url=llm_url, config=codex_config_values),
        environment=config_pb2.Environment(
            supervision="systemd",
            resources=resources,
            console_autologin=env.vm_console_autologin,
            agent_uid=107,
            agent_gid=107,
            block_devices=(disks["workspace"]["device"],),
            executor=env.vm_executor,
        ),
    )
    return {
        files["runtime_config"]: compact_json_config(config),
        files["runtime_environment"]: "".join(
            f'{name}="{value}"\n'
            for name, value in sorted(
                telemetry.service_environment(
                    env.namespace, "agentplane-environment-runtime", endpoint=platform_routes.listener_url(host=gateway)
                ).items()
            )
        ),
    }
