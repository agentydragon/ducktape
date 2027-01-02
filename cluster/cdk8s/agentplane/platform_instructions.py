"""Configure the first-party CLI routes for managed Environments."""

from dataclasses import dataclass

from agentplane.cli import config_pb2 as cli_config_pb2
from cluster.cdk8s.agentplane import docs, exposed_services, platform_routes
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.config_format import compact_json_config


@dataclass(frozen=True)
class ServiceUrls:
    """Routes supplied to the managed Environment's CLI."""

    docs: str
    rpc_services: cli_config_pb2.RpcServices


def service_urls(env: Environment, *, egress_host: str = "127.0.0.1") -> ServiceUrls:
    listener = platform_routes.listener_url(host=egress_host)
    return ServiceUrls(
        docs=f"http://{docs.tls_service(env.namespace).authority}",
        rpc_services=exposed_services.rpc_services(
            exposed_services.exposed_services(env.namespace), platform_listener=listener
        ),
    )


def agent_cli_environment(urls: ServiceUrls) -> dict[str, str]:
    """Return first-party service URLs; callers configure bearer credentials only when needed."""
    return {"AGENTPLANE_DOCS_URL": urls.docs, exposed_services.RPC_SERVICES_ENV: compact_json_config(urls.rpc_services)}
