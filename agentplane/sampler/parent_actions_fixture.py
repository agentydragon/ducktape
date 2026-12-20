"""Real workload CLI and Actions peers for the sampler gateway process fixture."""

import asyncio
import ssl
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
from google.protobuf import duration_pb2, json_format
from python.runfiles import Runfiles

from agentplane.action_service import config_pb2
from agentplane.action_service.catalog import EXECUTOR_KIND_BY_GROUP
from agentplane.egress.sidecar.config_pb2 import PlatformRoute, RouteTransport
from agentplane.egress.testing.sidecar_process import sidecar_process, sidecar_proxy
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ACTIONS_URI, EGRESS_PROXY_URI, HISTORY_SERVICE_URI, SESSION_DISPATCHER_URI
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.testing.go_process import GrpcHealth, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import issue_workload_leaf, server_tls_context
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import create_temporary_database
from util.net import listen_tcp


@dataclass(frozen=True)
class WorkloadActions:
    cli: Path
    origin: str


@asynccontextmanager
async def workload_actions(
    sandbox: SandboxCluster,
    dispatcher: DispatcherProcess,
    history: GoHistoryService,
    postgres_admin_url: str,
    directory: Path,
) -> AsyncIterator[WorkloadActions]:
    await asyncio.to_thread(directory.mkdir)
    runfiles = Runfiles.CreateOrRaise().root()
    environments = dispatcher.environment_service
    ca, ca_file = environments.ca, environments.ca_file

    def leaf(name: str, uri: str) -> tuple[Path, Path]:
        path = directory / name
        path.mkdir()
        return issue_workload_leaf(ca, uri, path, dns_name="localhost")

    server_cert, server_key = leaf("server", ACTIONS_URI)
    client_cert, client_key = leaf("client", ACTIONS_URI)
    workload_certificate = leaf("workload", sandbox.environment_runtime_identity_uri)

    def client_tls(uri: str) -> peertls_config_pb2.ClientTLS:
        return peertls_config_pb2.ClientTLS(
            ca_file=str(ca_file),
            server_uri=uri,
            cert_file=str(client_cert),
            key_file=str(client_key),
            client_uri=ACTIONS_URI,
        )

    def peer(target: str, uri: str) -> config_pb2.ServicePeer:
        return config_pb2.ServicePeer(
            target=target, request_timeout=duration_pb2.Duration(seconds=10), tls=client_tls(uri)
        )

    async with AsyncExitStack() as stack:
        bound = stack.enter_context(listen_tcp())
        fd = bound.socket.fileno()
        db = stack.enter_context(create_temporary_database(postgres_admin_url, "parent_actions_" + uuid4().hex))
        target = f"localhost:{bound.port}"
        settings = config_pb2.Settings(
            rpc=listener_pb2.Listener(
                listen_address=f"fd:{fd}",
                tls=listener_pb2.TLS(cert_file=str(server_cert), key_file=str(server_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            policy_namespace=sandbox.namespace,
            policy_service=sandbox.policy_controller.peer(ACTIONS_URI),
            caller_service_account_namespaces=[sandbox.namespace],
            action_groups={
                group: config_pb2.ActionGroup(
                    title=group.title(),
                    description=f"Test {group} caller delegation.",
                    executor=config_pb2.Executor(
                        executor_kind=EXECUTOR_KIND_BY_GROUP[group], description="Execute as the caller's Identity."
                    ),
                )
                for group in ("environments", "sessions", "history")
            },
            session_delegation_dispatcher=peer(dispatcher.target, SESSION_DISPATCHER_URI),
            session_delegation_history=peer(history.read_target, HISTORY_SERVICE_URI),
            environment_service=peer(environments.target, environments.tls.server_uri),
        )
        config = directory / "actions.json"
        config.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))
        await stack.enter_async_context(
            go_process(
                runfiles / "ducktape/agentplane/action_service/cmd/actions_/actions",
                env={
                    "AGENTPLANE_ACTIONS_CONFIG_FILE": str(config),
                    "AGENTPLANE_ACTIONS_DATABASE_URL": go_postgres_url(db),
                },
                stderr=undeclared_outputs_dir() / "parent-actions.log",
                readiness=GrpcHealth(bound.port, grpc.ssl_channel_credentials(ca.cert_pem)),
                grace_s=10,
                pass_fds=(fd,),
            )
        )
        bound.socket.close()
        proxy_tls = server_tls_context(*leaf("proxy", EGRESS_PROXY_URI))
        proxy_tls.load_verify_locations(cafile=str(ca_file))
        proxy_tls.verify_mode = ssl.CERT_REQUIRED
        ingress = await stack.enter_async_context(history_ingress(target, proxy_tls=proxy_tls))
        assert ingress.svid is not None
        sidecar = await stack.enter_async_context(
            sidecar_process(
                proxy=sidecar_proxy(ingress.svid.proxy_address, ca_file=ca_file, certificate=workload_certificate),
                platform_routes={
                    "actions": PlatformRoute(
                        service_prefixes=["/agentplane.action_service.ActionService/"],
                        upstream=target,
                        transport=RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=ACTIONS_URI)),
                    )
                },
            )
        )
        route = sidecar.platform_route_listener

        def install_cli() -> Path:
            destination = directory / "agentplane"
            binary = runfiles / "ducktape/agentplane/cli/cmd/agentplane_/agentplane"
            destination.write_bytes(binary.read_bytes())
            destination.chmod(0o755)
            return destination

        cli = await asyncio.to_thread(install_cli)
        yield WorkloadActions(cli, f"http://{route.host}:{route.port}")
