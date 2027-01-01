"""Runtime configuration for KubeVirt guests."""

from __future__ import annotations

from collections.abc import Mapping

from agentplane.egress.platform_routes import PLATFORM_ROUTES_PORT
from agentplane.env import config_pb2
from agentplane.env.config import CA_BUNDLE, JAVA_TRUST_STORE

# Aliased: the Environment Runtime's schema module is also `config_pb2`.
from agentplane.net.peertls import config_pb2 as peertls_config
from cluster.cdk8s.agentplane import launcher_relay, platform_routes, telemetry, workload_pod
from cluster.cdk8s.agentplane.codex_config import CodexConfigValue
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.environment_runtime_settings import runtime_settings
from cluster.cdk8s.agentplane.guest_contract import KUBEVIRT
from cluster.cdk8s.agentplane.platform_instructions import agent_cli_environment, service_urls
from cluster.cdk8s.config_format import compact_json_config

_ENVIRONMENT_RUNTIME_PORT = 9090


def guest_config_data(
    env: Environment,
    *,
    session_reconcile_concurrency: int | None = None,
    codex_readiness: config_pb2.CodexReadiness | None = None,
    codex_config_values: Mapping[str, CodexConfigValue],
) -> dict[str, str]:
    resources = env.vm_resources
    if resources is None:
        raise ValueError("VM Environmentes require vm_resources")
    gateway = launcher_relay.GUEST_GATEWAY
    disks = KUBEVIRT["disks"]
    state = KUBEVIRT["state"]
    runtime_tls = KUBEVIRT["environment_runtime_tls"]
    runtime_trust = KUBEVIRT["environment_runtime_trust"]
    files = KUBEVIRT["files"]

    def guest_address(port: int) -> str:
        return f"{gateway}:{port}"

    proxy = f"http://{guest_address(workload_pod.SIDECAR_LISTEN_PORT)}"
    no_proxy = f"127.0.0.1,localhost,{gateway}"
    network = {
        **dict.fromkeys(workload_pod.PROXY_VAR_NAMES, proxy),
        **dict.fromkeys(workload_pod.NO_PROXY_VAR_NAMES, no_proxy),
        **dict.fromkeys((*workload_pod.CA_BUNDLE_VAR_NAMES, "NIX_SSL_CERT_FILE", "PIP_CERT"), str(CA_BUNDLE)),
    }
    command_environment = config_pb2.EnvironmentVariables(
        values={
            **network,
            **env.workload_env,
            **agent_cli_environment(service_urls(env, egress_host=gateway)),
            "HOME": f"{state['mount']}/home",
            "USER": "agent",
            "LOGNAME": "agent",
            "PATH": f"/run/current-system/sw/bin:{disks['runtime']['mount']}/bin",
            "TZDIR": "/usr/share/zoneinfo",
            "JAVA_TOOL_OPTIONS": f"-Djavax.net.ssl.trustStore={JAVA_TRUST_STORE} -Djavax.net.ssl.trustStoreType=PKCS12",
        }
    )
    config = runtime_settings(
        env,
        session_reconcile_concurrency=session_reconcile_concurrency,
        codex_readiness=codex_readiness,
        codex_config_values=codex_config_values,
        state_dir=state["mount"],
        workspace_root=disks["workspace"]["mount"],
        control=config_pb2.EnvironmentRuntimeControl(
            listen_address=f"0.0.0.0:{_ENVIRONMENT_RUNTIME_PORT}",
            security=peertls_config.Security(
                mtls=peertls_config.TLS(
                    cert_file=f"{runtime_tls['runtime_path']}/tls.crt",
                    key_file=f"{runtime_tls['runtime_path']}/tls.key",
                    ca_file=f"{runtime_trust['mount']}/{runtime_trust['key']}",
                    client_ca_file=(
                        f"{KUBEVIRT['environment_runtime_workload_trust']['mount']}/"
                        f"{KUBEVIRT['environment_runtime_workload_trust']['key']}"
                    ),
                )
            ),
        ),
        history_proxy_address=guest_address(workload_pod.SIDECAR_LISTEN_PORT),
        model_config_target=guest_address(PLATFORM_ROUTES_PORT),
        egress_host=gateway,
        environment_runtime_environment=config_pb2.EnvironmentVariables(values=network),
        harness_environment=command_environment,
        process_environment=command_environment,
        claude_binary="/run/current-system/sw/bin/claude",
        codex_binary="/run/current-system/sw/bin/codex",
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
