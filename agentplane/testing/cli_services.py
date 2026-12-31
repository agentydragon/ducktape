"""The `agentplane` CLI's service list, for tests that run the CLI."""

from collections.abc import Mapping

from google.protobuf.descriptor import ServiceDescriptor
from google.protobuf.json_format import MessageToJson

from agentplane.cli import config_pb2

# The CLI reads it as `invocation.RPCServicesVariable`; cdk8s renders it as `exposed_services.RPC_SERVICES_ENV`.
RPC_SERVICES_ENV = "AGENTPLANE_RPC_SERVICES"


def rpc_services_env(services: Mapping[str, tuple[ServiceDescriptor, str]]) -> dict[str, str]:
    """`services` maps each name `agentplane rpc` takes to the service it lists and that service's URL."""
    listed = config_pb2.RpcServices(
        services=[
            config_pb2.RpcService(name=name, service=descriptor.full_name, url=url)
            for name, (descriptor, url) in services.items()
        ]
    )
    return {RPC_SERVICES_ENV: MessageToJson(listed, indent=None)}
