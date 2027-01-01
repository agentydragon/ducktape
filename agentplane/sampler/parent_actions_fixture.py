"""Real workload CLI and Actions peers for the sampler gateway process fixture."""

import asyncio
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
from google.protobuf import duration_pb2, json_format
from python.runfiles import Runfiles

from agentplane.action_service import config_pb2
from agentplane.action_service.api import execution_profile_mode_pb2, executor_kind_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.egress.testing.sidecar_process import workload_cli_origin
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ACTIONS_URI, HISTORY_SERVICE_URI, SESSION_DISPATCHER_URI
from agentplane.postgres.background import testing as background_testing
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE
from agentplane.testing.go_process import GrpcHealth, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import issue_workload_leaf
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import create_temporary_database
from util.net import listen_tcp

# The Deployment each group's endpoint stands in for.
_ENDPOINT_BY_GROUP = {
    "environments": "environments",
    "sessions": "sessions",
    "history": "history",
    "history_wait": "history",
}
# The service each grpc group's executor names.
_SERVICE_BY_GROUP = {
    "environments": environment_service_pb2.DESCRIPTOR.services_by_name["EnvironmentService"].full_name,
    "sessions": session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"].full_name,
    "history": history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"].full_name,
}


@dataclass(frozen=True)
class WorkloadActions:
    cli: Path
    origin: str
    sessions: str
    history: str


@asynccontextmanager
async def workload_actions(
    environment: EnvironmentCluster,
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
            database_pool=DatabasePool(max_open=6, max_idle=4),
            worker_timing=config_pb2.WorkerTiming(
                lease=duration_pb2.Duration(seconds=30),
                sweep=duration_pb2.Duration(seconds=5),
                executor_heartbeat=duration_pb2.Duration(seconds=10),
                executor_health_timeout=duration_pb2.Duration(seconds=45),
                drain=duration_pb2.Duration(seconds=20),
                stop=duration_pb2.Duration(seconds=5),
            ),
            mcp_executor_timing=config_pb2.McpExecutorTiming(
                refresh=duration_pb2.Duration(seconds=19),
                lifecycle=duration_pb2.Duration(seconds=3),
                execution=duration_pb2.Duration(seconds=23),
                stable=duration_pb2.Duration(seconds=4),
            ),
            push_timing=config_pb2.PushTiming(
                sweep=duration_pb2.Duration(seconds=11),
                retry=duration_pb2.Duration(seconds=2),
                send=duration_pb2.Duration(seconds=7),
            ),
            rpc=listener_pb2.Listener(
                listen_address=f"fd:{fd}",
                tls=listener_pb2.TLS(cert_file=str(server_cert), key_file=str(server_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            background_migrations=background_testing.runner(),
            policy_namespace=environment.namespace,
            policy_service=environment.policy_controller.peer(ACTIONS_URI),
            caller_service_account_namespaces=[environment.namespace],
            execution_profiles={
                CALLER_PROFILE: config_pb2.ExecutionProfile(
                    execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
                    description="Fixture caller profile: the submitting Identity.",
                    allow_named_identity=True,
                )
            },
            action_groups={
                group: config_pb2.ActionGroup(
                    title=group.title(),
                    description=f"Test {group} Actions.",
                    caller_profile_id=CALLER_PROFILE,
                    executor=(
                        config_pb2.Executor(
                            executor_kind=executor_kind_pb2.EXECUTOR_KIND_HISTORY_WAIT,
                            description="Execute with the selected authority.",
                            endpoint=endpoint,
                        )
                        if group == "history_wait"
                        else config_pb2.Executor(
                            executor_kind=executor_kind_pb2.EXECUTOR_KIND_GRPC,
                            description="Execute with the selected authority.",
                            endpoint=endpoint,
                            service=_SERVICE_BY_GROUP[group],
                        )
                    ),
                )
                for group, endpoint in _ENDPOINT_BY_GROUP.items()
            },
            grpc_endpoints={
                "environments": peer(environments.target, environments.tls.server_uri),
                "sessions": peer(dispatcher.target, SESSION_DISPATCHER_URI),
                "history": peer(history.read_target, HISTORY_SERVICE_URI),
            },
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

        async def route(address: str, uri: str, service: str) -> str:
            return await stack.enter_async_context(
                workload_cli_origin(
                    ca=ca,
                    ca_file=ca_file,
                    workload_uri=environment.environment_runtime_identity_uri,
                    target=address,
                    server_uri=uri,
                    service_prefix=f"/{service}/",
                )
            )

        def install_cli() -> Path:
            destination = directory / "agentplane"
            binary = runfiles / "ducktape/agentplane/cli/cmd/agentplane_/agentplane"
            destination.write_bytes(binary.read_bytes())
            destination.chmod(0o755)
            return destination

        cli = await asyncio.to_thread(install_cli)
        yield WorkloadActions(
            cli,
            await route(target, ACTIONS_URI, "agentplane.action_service.ActionService"),
            await route(
                dispatcher.target,
                SESSION_DISPATCHER_URI,
                "agentplane.runner_gateway.dispatcher.SessionDispatcherService",
            ),
            await route(history.read_target, HISTORY_SERVICE_URI, "agentplane.history_service.HistoryService"),
        )
