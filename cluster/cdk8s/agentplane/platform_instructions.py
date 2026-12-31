"""Render the deployment-wide Session guide and related environment values."""

from dataclasses import dataclass

from agentplane.cli import config_pb2 as cli_config_pb2
from agentplane.session_instructions.platform_instructions import SessionRuntime, render_platform_instructions
from cluster.cdk8s.agentplane import actions, docs, exposed_services, platform_routes, session_dispatcher
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.config_format import compact_json_config


@dataclass(frozen=True)
class ServiceUrls:
    """The base URLs of the services a Session calls, as the platform instructions list them."""

    platform_routes: str
    actions: str
    sessions: str
    docs: str
    rpc_services: cli_config_pb2.RpcServices


def service_urls(env: Environment, *, egress_host: str = "127.0.0.1") -> ServiceUrls:
    actions_service = actions.service(env.namespace)
    sessions_service = session_dispatcher.sessions_service(env.namespace)
    listener = platform_routes.listener_url(host=egress_host)
    return ServiceUrls(
        platform_routes=listener,
        actions=f"http://{actions_service.authority}",
        sessions=f"http://{sessions_service.authority}",
        docs=f"http://{docs.tls_service(env.namespace).authority}",
        rpc_services=exposed_services.rpc_services(
            exposed_services.exposed_services(env.namespace), platform_listener=listener
        ),
    )


def platform_instructions(env: Environment, *, session_runtime: SessionRuntime, egress_host: str = "127.0.0.1") -> str:
    """Render the full platform guide with this environment's service URLs."""
    urls = service_urls(env, egress_host=egress_host)
    return render_platform_instructions(
        egress_api_url=urls.platform_routes,
        actions_service_url=urls.actions,
        sessions_service_url=urls.sessions,
        environments_service_url=urls.platform_routes,
        docs_service_url=urls.docs,
        session_runtime=session_runtime,
    )


def agent_cli_environment(urls: ServiceUrls) -> dict[str, str]:
    """Return first-party service URLs; callers configure bearer credentials only when needed."""
    return {
        "AGENTPLANE_DOCS_URL": urls.docs,
        exposed_services.RPC_SERVICES_ENV: compact_json_config(urls.rpc_services),
        # CLEANUP(added 2026-12-31): Remove these once the CLIs that read AGENTPLANE_RPC_SERVICES are pinned: the
        #   staging `agentplane-runner-disk` image (Pods and VMs), with no Environment left on an older one, and the
        #   `agentplane-cli` pin in nix/artifact-pins.json (sandbox, build and openclaw images).
        "AGENTPLANE_ACTIONS_URL": urls.actions,
        "AGENTPLANE_SESSIONS_URL": urls.sessions,
        "AGENTPLANE_ENVIRONMENTS_URL": urls.platform_routes,
        "AGENTPLANE_HISTORY_URL": urls.platform_routes,
        "AGENTPLANE_EGRESS_GRPC_URL": urls.platform_routes,
        "AGENTPLANE_POLICY_URL": urls.platform_routes,
    }
