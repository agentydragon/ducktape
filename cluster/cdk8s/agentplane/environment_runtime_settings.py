"""Build the Runtime settings shared by Pod and VM placements."""

from __future__ import annotations

from collections.abc import Mapping

from agentplane.env import config_pb2
from agentplane.env.execution_limits import standard_codex_readiness
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.session_instructions.platform_instructions import SessionRuntime
from cluster.cdk8s.agentplane import history_service, llm_ingress
from cluster.cdk8s.agentplane.codex_config import CodexConfigValue, codex_config
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.platform_instructions import platform_instructions


def runtime_settings(
    env: Environment,
    *,
    session_reconcile_concurrency: int | None,
    codex_readiness: config_pb2.CodexReadiness | None,
    codex_config_values: Mapping[str, CodexConfigValue],
    state_dir: str,
    workspace_root: str,
    control: config_pb2.EnvironmentRuntimeControl,
    history_proxy_address: str,
    model_config_target: str,
    egress_host: str,
    harness_environment: config_pb2.EnvironmentVariables,
    process_environment: config_pb2.EnvironmentVariables,
    claude_binary: str,
    codex_binary: str,
    environment: config_pb2.Environment,
    environment_runtime_environment: config_pb2.EnvironmentVariables | None = None,
) -> config_pb2.Configuration:
    llm_url = llm_ingress.proxied_url(env.namespace)
    return config_pb2.Configuration(
        version=3,
        deadlines=env.runtime_deadlines,
        session_reconcile_concurrency=session_reconcile_concurrency,
        codex_readiness=codex_readiness if codex_readiness is not None else standard_codex_readiness(),
        state_dir=state_dir,
        workspace_root=workspace_root,
        control=control,
        ingress=config_pb2.Endpoint(
            target=history_service.service(env.namespace).authority,
            svid=config_pb2.SVIDEndpoint(server_uri=HISTORY_SERVICE_URI, proxy_address=history_proxy_address),
        ),
        model_config_target=model_config_target,
        platform_instructions=platform_instructions(
            env, session_runtime=SessionRuntime.NATIVE_HARNESS, egress_host=egress_host
        ),
        environment_runtime_environment=environment_runtime_environment,
        harness_environment=harness_environment,
        process_environment=process_environment,
        claude=config_pb2.Harness(binary=claude_binary, base_url=llm_url, token_env="ANTHROPIC_AUTH_TOKEN"),
        codex=codex_config(binary=codex_binary, llm_url=llm_url, config=codex_config_values),
        environment=environment,
    )
