"""Real workload CLI and Actions peers for the sampler gateway process fixture."""

import asyncio
import ssl
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
import yaml
from python.runfiles import Runfiles

from agentplane.action_service import settings as actions
from agentplane.action_service.catalog import ActionGroup
from agentplane.action_service.session_delegation.binding import SessionDelegationExecutorBinding
from agentplane.egress.platform_routes import (
    PLATFORM_ROUTES_LISTEN_ADDRESS,
    PlatformRoute,
    PlatformRoutes,
    TLSConnectRouteTransport,
)
from agentplane.egress.sidecar_config import Proxy, SpiffeProxyAuth, TLSProxyTransport
from agentplane.egress.testing.sidecar_process import sidecar_process
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.identity.auth.listener import TLS, Listener, SPIFFEAuth
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    EGRESS_PROXY_URI,
    HISTORY_SERVICE_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
)
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.testing.go_process import GrpcHealth, go_process
from agentplane.testing.tls import issue_workload_leaf, server_tls_context
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import create_temporary_database
from util.db_url import render_postgresql_url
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
    workload_cert, workload_key = leaf("workload", sandbox.environment_runtime_identity_uri)

    def client_tls(uri: str) -> ClientTLS:
        return ClientTLS(
            ca_file=ca_file, server_uri=uri, cert_file=client_cert, key_file=client_key, client_uri=ACTIONS_URI
        )

    def peer(target: str, uri: str) -> actions.ServicePeer:
        return actions.ServicePeer(target=target, request_timeout_s=10, tls=client_tls(uri))

    async with AsyncExitStack() as stack:
        with listen_tcp() as listener:
            port = listener.port
        db = stack.enter_context(create_temporary_database(postgres_admin_url, "parent_actions_" + uuid4().hex))
        target = f"localhost:{port}"
        settings = actions.Settings(
            rpc=Listener(
                listen_address=target,
                tls=TLS(cert_file=server_cert, key_file=server_key),
                auth=[SPIFFEAuth(ca_file=ca_file)],
            ),
            policy_namespace=sandbox.namespace,
            policy_service=sandbox.policy_controller.peer(ACTIONS_URI),
            caller_service_account_namespaces={sandbox.namespace},
            action_groups={
                group: ActionGroup(
                    title=group.title(),
                    description=f"Test {group} caller delegation.",
                    executor=SessionDelegationExecutorBinding(description="Execute as the caller's Identity."),
                )
                for group in ("environments", "sessions", "history")
            },
            session_delegation_dispatcher=peer(dispatcher.target, SESSION_DISPATCHER_URI),
            session_delegation_history=peer(history.read_target, HISTORY_SERVICE_URI),
            environment_service=actions.EnvironmentServicePeer(
                target=environments.target, request_timeout_s=10, tls=client_tls(environments.tls.server_uri)
            ),
        )
        config = directory / "actions.yaml"
        config.write_text(yaml.safe_dump(settings.model_dump(mode="json", exclude_none=True)))
        await stack.enter_async_context(
            go_process(
                runfiles / "ducktape/agentplane/action_service/cmd/actions_/actions",
                env={
                    settings.config_file_env: str(config),
                    settings.database_url_env: render_postgresql_url(db, "postgresql", query={"sslmode": "disable"}),
                },
                stderr=undeclared_outputs_dir() / "parent-actions.log",
                readiness=GrpcHealth(port, grpc.ssl_channel_credentials(ca.cert_pem)),
                grace_s=10,
            )
        )
        proxy_tls = server_tls_context(*leaf("proxy", EGRESS_PROXY_URI))
        proxy_tls.load_verify_locations(cafile=str(ca_file))
        proxy_tls.verify_mode = ssl.CERT_REQUIRED
        ingress = await stack.enter_async_context(history_ingress(target, proxy_tls=proxy_tls))
        assert ingress.svid is not None
        sidecar = await stack.enter_async_context(
            sidecar_process(
                proxy=Proxy(
                    address=ingress.svid.proxy_address,
                    transport=TLSProxyTransport(
                        ca_file=ca_file, auth=SpiffeProxyAuth(cert_file=workload_cert, key_file=workload_key)
                    ),
                    connect_handshake_timeout_seconds=10,
                    max_connect_refusal_body_bytes=64 * 1024,
                ),
                platform_routes=PlatformRoutes(
                    listen_address=PLATFORM_ROUTES_LISTEN_ADDRESS,
                    routes={
                        "actions": PlatformRoute(
                            service_prefixes=("/agentplane.action_service.ActionService/",),
                            upstream=target,
                            transport=TLSConnectRouteTransport(server_uri=ACTIONS_URI),
                        )
                    },
                ),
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
