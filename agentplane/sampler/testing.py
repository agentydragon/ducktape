"""Real sampler fixtures; provider and service certificates are scripted boundaries."""

import asyncio
import json
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from itertools import count
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any, Self, override
from uuid import uuid4

import grpc
from google.protobuf import duration_pb2, json_format
from google.protobuf.message import Message
from python.runfiles import Runfiles
from sqlalchemy import text
from sqlalchemy.engine import make_url

from agentplane.code_mode import cell_pb2, supervisor_limits_pb2
from agentplane.env.native.testing.model_endpoint import ModelEndpoint, ModelExchange
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI, SESSIONS_URI
from agentplane.postgres.background import runner_pb2
from agentplane.proto import backoff_pb2, identity_pb2, session_pb2
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.sampler import config_pb2
from agentplane.sampler.api import sampler_admin_pb2_grpc
from agentplane.sampler.service_callers import service_caller_methods
from agentplane.sampler.supervisor import config_pb2 as supervisor_config_pb2
from agentplane.testing.go_process import GoProcess, GrpcHealth, WhileStopped, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import issue_workload_leaf, make_ca
from testing.sqlalchemy_engines import postgres_async_engine
from util.net import listen_tcp

# The Session `create_request` creates.
SESSION_ID = "079bd706-77b3-4b71-8c7e-605a7e19324c"


@dataclass
class Request:
    body: dict[str, Any]
    stream: bool


@dataclass
class SamplerTestClient:
    harness_host: harness_host_pb2_grpc.HarnessHostStub
    admin: sampler_admin_pb2_grpc.SamplerAdminServiceAsyncStub
    target: str
    client_tls: peertls_config_pb2.ClientTLS
    process: GoProcess
    _restart: Callable[[WhileStopped | None], Awaitable[GoProcess]]

    async def crash(self, *, while_stopped: WhileStopped | None = None) -> None:
        """SIGKILL the sampler as a forced Pod deletion would, then start a successor on the same listeners.

        The dead process keeps its Session leases until they run out or the test ends them.
        """
        await self.process.kill()
        self.process = await self._restart(while_stopped)


class Endpoint(ModelEndpoint[Request]):
    @override
    def _parse_request(self, value: Any) -> Request:
        return Request(value, value["stream"])

    async def next(self) -> ModelExchange[Request]:
        return await asyncio.wait_for(self._next_exchange(), timeout=10)

    async def next_after_cold_tool(self) -> ModelExchange[Request]:
        # The follow-up includes Code Mode worker startup and several executor RPCs.
        return await asyncio.wait_for(self._next_exchange(), timeout=30)

    async def __aenter__(self) -> Self:
        await self.start()
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.stop()


def settings(
    endpoint: str,
    executor_target: str | None,
    codex_binary: str,
    logs: Path,
    *,
    identity_executor: config_pb2.IdentityExecutor | None = None,
    history_target: str | None = None,
    history_tls: peertls_config_pb2.ClientTLS | None = None,
) -> config_pb2.Settings:
    return config_pb2.Settings(
        database_pool=DatabasePool(max_open=28, max_idle=16),
        rpc=listener_pb2.Listener(
            listen_address="127.0.0.1:0",
            tls=listener_pb2.TLS(cert_file="/fixture/tls.crt", key_file="/fixture/tls.key"),
            spiffe=listener_pb2.SpiffeAuth(ca_file="/fixture/ca.crt"),
        ),
        connections={
            "provider": config_pb2.Connection(
                base_url=endpoint, auth=config_pb2.Auth(bearer=config_pb2.BearerAuth(credential="test-key"))
            )
        },
        models={"test-model": responses_model("test-model"), "second-model": responses_model("second-model")},
        platform_instructions="Fixture Agentplane guidance.",
        service_caller_methods=service_caller_methods([SESSIONS_URI]),
        # Still required by the production schema until the old settings are retired.
        code_mode_pool_calls=config_pb2.CodeModePoolCallLimits(
            max_in_flight=8, rescan_interval=duration_pb2.Duration(nanos=100_000_000)
        ),
        code_mode_cell_limits=cell_pb2.CellLimits(
            heap_bytes=16 << 20,
            external_bytes=1 << 20,
            run_time=duration_pb2.Duration(seconds=120),
            unread_output_bytes=1 << 20,
            store_value_bytes=64 << 10,
            store_session_keys=64,
            store_session_bytes=1 << 20,
            call_result_bytes=4 << 20,
        ),
        code_mode_pool_reader=config_pb2.CodeModePoolReaderLimits(recovery_batch=16, max_event_window=32),
        executor_inherit="all",
        executor_codex=codex_binary,
        logs=str(logs),
        history_target=history_target,
        history_tls=history_tls,
        identity_executor=identity_executor,
        insecure_localtest_direct_executor=(
            config_pb2.DirectExecutor(target=executor_target) if executor_target is not None else None
        ),
        max_live_sessions=2,
        tool_budgets=config_pb2.ToolBudgets(
            foreground_yield_ms=30_000,
            background_yield_ms=300_000,
            view_image_bytes=32 << 20,
            prompt_image_input_bytes=1 << 30,
            code_mode_default_output_tokens=10_000,
        ),
        buffer_limits=config_pb2.BufferLimits(content_working_set_bytes=1 << 20, content_working_set_entries=1024),
        # Tests run every background migration at once: their databases are small and have no replication slots.
        background_migrations=runner_pb2.Runner(
            lease=duration_pb2.Duration(seconds=60),
            lock_timeout=duration_pb2.Duration(seconds=1),
            batch_delay=duration_pb2.Duration(),
            pass_delay=duration_pb2.Duration(),
            poll=duration_pb2.Duration(seconds=1),
            max_retained_wal_bytes=1 << 30,
            status_interval=duration_pb2.Duration(seconds=1),
        ),
        rpc_timeout=duration_pb2.Duration(seconds=10),
        lease=duration_pb2.Duration(seconds=60),
        setup_script_timeout=duration_pb2.Duration(seconds=3600),
        setup_executor_retry=backoff_pb2.ExponentialBackoff(
            initial=duration_pb2.Duration(seconds=1), max=duration_pb2.Duration(seconds=1), max_attempts=0
        ),
        effect_journal_timeout=duration_pb2.Duration(seconds=5),
        database_operation_timeout=duration_pb2.Duration(seconds=10),
        executor_cleanup_timeout=duration_pb2.Duration(seconds=5),
        interrupt_cleanup_timeout=duration_pb2.Duration(seconds=15),
        history_export_timeout=duration_pb2.Duration(seconds=30),
        code_mode_max_yield_time=duration_pb2.Duration(seconds=300),
        executor_initialize_timeout=duration_pb2.Duration(seconds=30),
        executor_reconnect_timeout=duration_pb2.Duration(seconds=120),
        provider_response_header_timeout=duration_pb2.Duration(seconds=120),
        provider_idle_timeout=duration_pb2.Duration(seconds=600),
        provider_progress_lease_coalescing=duration_pb2.Duration(seconds=30),
        provider_retry=backoff_pb2.ExponentialBackoff(
            initial=duration_pb2.Duration(seconds=1), max=duration_pb2.Duration(seconds=30), multiplier=2
        ),
        provider_retry_window=duration_pb2.Duration(seconds=600),
        shutdown_drain_timeout=duration_pb2.Duration(seconds=40),
        shutdown_budget=duration_pb2.Duration(seconds=55),
    )


def with_fields[M: Message](message: M, **fields: Any) -> M:
    """A copy of `message` whose `fields` replace its own; repeated and map fields are replaced whole."""
    updated = type(message)()
    updated.CopyFrom(message)
    for name in fields:
        updated.ClearField(name)
    updated.MergeFrom(type(message)(**fields))
    return updated


def responses_model(provider_model: str) -> config_pb2.Model:
    """A Responses Lite route on the fixture `provider` connection with freeform exec."""
    return config_pb2.Model(
        connection="provider",
        provider_model=provider_model,
        reasoning_efforts=["", "high"],
        api="responses",
        responses=config_pb2.Responses(api_dialect=config_pb2.RESPONSES_DIALECT_LITE),
        exec_tool_encoding=config_pb2.EXEC_ENCODING_FREEFORM,
    )


def create_request(cwd: Path) -> harness_host_pb2.CreateSessionRequest:
    return harness_host_pb2.CreateSessionRequest(
        session_id=SESSION_ID,
        spec=session_pb2.SessionSpec(
            placement=session_pb2.SessionPlacement(
                central_sampler_v1=session_pb2.CentralSamplerV1Placement(
                    executor_environment_uid="test-environment-uid"
                )
            ),
            cwd=str(cwd),
            model="test-model",
        ),
        execution_identity=identity_pb2.Identity(name="test-identity", uid="test-identity-uid"),
    )


@asynccontextmanager
async def supervisor_login(database_url: str) -> AsyncIterator[tuple[str, str]]:
    """Provision an isolated login; the Sampler's startup migration grants its table access."""
    role = "fixture_supervisor_" + uuid4().hex
    password = "fixture-password"
    async with postgres_async_engine(database_url) as engine:
        async with engine.begin() as db:
            await db.execute(text(f"CREATE ROLE {role} LOGIN PASSWORD '{password}'"))
        try:
            url = make_url(go_postgres_url(database_url)).set(username=role, password=password)
            yield role, url.render_as_string(hide_password=False)
        finally:
            async with engine.begin() as db:
                await db.execute(text(f"DROP OWNED BY {role}"))
                await db.execute(text(f"DROP ROLE {role}"))


@asynccontextmanager
async def go_supervisor(
    directory: Path, database_url: str, limits: cell_pb2.CellLimits, *, wait_snapshot_url: str | None = None
) -> AsyncIterator[None]:
    root = Runfiles.CreateOrRaise().root() / "ducktape/agentplane"
    with listen_tcp() as listener:
        fd = listener.socket.fileno()
        config = supervisor_config_pb2.Settings(
            worker_path=str(root / "code_mode/rust_worker/code_mode_worker"),
            database_pool=DatabasePool(max_open=6, max_idle=2),
            startup_timeout=duration_pb2.Duration(seconds=10),
            health_listen=f"fd:{fd}",
            limits=supervisor_limits_pb2.SupervisorLimits(
                max_live_cells=4,
                max_live_cells_per_session=4,
                claim_scan_sessions=4,
                cell_max_heap_bytes=limits.heap_bytes,
                cell_max_external_bytes=limits.external_bytes,
                cell_max_unread_output_bytes=limits.unread_output_bytes,
                cell_max_run_time=limits.run_time,
                max_event_bytes=1 << 20,
                max_output_batch_bytes=1 << 20,
                max_worker_message_bytes=5 << 20,
                max_worker_pending_requests=8,
                max_timers=8,
                max_worker_log_bytes=4 << 10,
                cell_lease_duration=duration_pb2.Duration(seconds=15),
                cell_renew_interval=duration_pb2.Duration(seconds=2),
                rescan_interval=duration_pb2.Duration(nanos=100_000_000),
                # Allow slow inbox reads on CI without stopping the worker
                # before the system test reaches its intended fault.
                db_operation_timeout=duration_pb2.Duration(seconds=3),
                output_flush_interval=duration_pb2.Duration(nanos=10_000_000),
                worker_start_timeout=duration_pb2.Duration(seconds=5),
                drain_grace=duration_pb2.Duration(seconds=1),
                cancel_budget=duration_pb2.Duration(seconds=2),
                worker_reap_timeout=duration_pb2.Duration(seconds=2),
            ),
        )
        path = directory / "code-mode-supervisor.json"
        path.write_text(json_format.MessageToJson(config, preserving_proto_field_name=True))
        binary = "code_mode_supervisor"
        env = {
            "AGENTPLANE_CODE_MODE_SUPERVISOR_CONFIG": str(path),
            "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL": database_url,
        }
        if wait_snapshot_url is not None:
            binary = "code_mode_supervisor_wait_fixture"
            env["TEST_PG_WAIT_SNAPSHOT_DSN"] = go_postgres_url(wait_snapshot_url)
            env["TEST_PG_WAIT_SNAPSHOT_PATH"] = str(directory / "code-mode-callback-pg-waits.json")
        async with go_process(
            root / "sampler/supervisor" / f"{binary}_" / binary,
            env=env,
            stderr=directory / "code-mode-supervisor.log",
            readiness=GrpcHealth(port=listener.port),
            grace_s=6,
            pass_fds=(fd,),
        ):
            yield


@asynccontextmanager
async def go_sampler(
    config: config_pb2.Settings, directory: Path, database_url: str, *, wait_snapshot_url: str | None = None
) -> AsyncIterator[SamplerTestClient]:
    """Run the Go binary with a verified service-SVID application listener."""
    await asyncio.to_thread(directory.mkdir, parents=True, exist_ok=True)
    async with (
        supervisor_login(database_url) as (role, supervisor_dsn),
        _go_sampler(
            with_fields(config, code_mode_supervisor_database_role=role),
            directory,
            database_url,
            supervisor_dsn,
            wait_snapshot_url=wait_snapshot_url,
        ) as sampler,
    ):
        yield sampler


@asynccontextmanager
async def _go_sampler(
    config: config_pb2.Settings,
    directory: Path,
    database_url: str,
    supervisor_dsn: str,
    *,
    wait_snapshot_url: str | None,
) -> AsyncIterator[SamplerTestClient]:
    binary = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/sampler/cmd/main_bin_/main_bin"
    with (
        listen_tcp() as health_listener,
        listen_tcp() as bound,
        TemporaryDirectory(prefix="sampler-credentials-") as credentials_directory,
    ):
        health_port = health_listener.port
        health_fd = health_listener.socket.fileno()
        credential_root = Path(credentials_directory)
        ca = make_ca("central sampler test CA")
        ca_file = credential_root / "sampler-ca.pem"
        ca_file.write_bytes(ca.cert_pem)
        server_directory = credential_root / "server"
        client_directory = credential_root / "client"
        server_directory.mkdir()
        client_directory.mkdir()
        server_cert, server_key = issue_workload_leaf(ca, CENTRAL_SAMPLER_URI, server_directory, dns_name="localhost")
        client_cert, client_key = issue_workload_leaf(ca, SESSIONS_URI, client_directory, dns_name="localhost")
        client_credentials = grpc.ssl_channel_credentials(
            root_certificates=ca.cert_pem,
            private_key=client_key.read_bytes(),
            certificate_chain=client_cert.read_bytes(),
        )
        fd = bound.socket.fileno()
        values = json_format.MessageToDict(config, preserving_proto_field_name=True)
        values["health_listen"] = f"fd:{health_fd}"
        values["rpc"] = {
            "listen_address": f"fd:{fd}",
            "tls": {"cert_file": str(server_cert), "key_file": str(server_key)},
            "spiffe": {"ca_file": str(ca_file)},
        }
        for index, (connection, connection_config) in enumerate(config.connections.items()):
            auth = connection_config.auth
            for method, source in (("bearer", auth.bearer), ("anthropic_api_key", auth.anthropic_api_key)):
                if not source.HasField("credential"):
                    continue
                # Configs are undeclared test outputs; credential contents must never be uploaded.
                token_path = Path(credentials_directory) / f"provider-{index}.token"
                token_path.write_text(source.credential)
                token_path.chmod(0o600)
                written = values["connections"][connection]["auth"][method]
                del written["credential"]
                written["credential_file"] = str(token_path)
        config_path = directory / "sampler-config.json"
        config_path.write_text(json.dumps(values))
        generations = count()
        async with AsyncExitStack() as processes:

            async def start() -> GoProcess:
                generation = next(generations)
                return await processes.enter_async_context(
                    go_process(
                        binary,
                        env={
                            "AGENTPLANE_CENTRAL_SAMPLER_CONFIG": str(config_path),
                            "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL": go_postgres_url(database_url),
                        },
                        stderr=directory / ("sampler.log" if generation == 0 else f"sampler-{generation}.log"),
                        readiness=GrpcHealth(port=health_port),
                        # After TERM the sampler lets a turn still waiting on its provider drain, then cleans up,
                        # within shutdown_budget; a shorter grace reports that drain as a hang.
                        grace_s=config.shutdown_budget.ToTimedelta().total_seconds(),
                        pass_fds=(fd, health_fd),
                    )
                )

            async def restart(while_stopped: WhileStopped | None) -> GoProcess:
                await processes.aclose()
                if while_stopped is not None:
                    await while_stopped()
                return await start()

            process = await start()
            target = f"localhost:{bound.port}"
            channel = grpc.aio.secure_channel(target, client_credentials)
            async with (
                channel,
                go_supervisor(
                    directory, supervisor_dsn, config.code_mode_cell_limits, wait_snapshot_url=wait_snapshot_url
                ),
            ):
                yield SamplerTestClient(
                    harness_host=harness_host_pb2_grpc.HarnessHostStub(channel),
                    admin=sampler_admin_pb2_grpc.SamplerAdminServiceStub(channel),
                    target=target,
                    client_tls=peertls_config_pb2.ClientTLS(
                        ca_file=str(ca_file),
                        server_uri=CENTRAL_SAMPLER_URI,
                        cert_file=str(client_cert),
                        key_file=str(client_key),
                        client_uri=SESSIONS_URI,
                    ),
                    process=process,
                    _restart=restart,
                )


@asynccontextmanager
async def service(config: config_pb2.Settings, database_url: str) -> AsyncIterator[SamplerTestClient]:
    async with go_sampler(config, Path(config.logs) / ("go-sampler-" + uuid4().hex), database_url) as stub:
        yield stub


async def host_session(stub: SamplerTestClient, session_id: str) -> harness_host_pb2.Session:
    """The sampler's own report of the Session: its active turn, its unsettled commands and any block."""
    listed: harness_host_pb2.ListSessionsResponse = await stub.harness_host.ListSessions(
        harness_host_pb2.ListSessionsRequest(), timeout=10
    )
    (session,) = [session for session in listed.sessions if session.session_id == session_id]
    return session


async def host_idle(stub: SamplerTestClient, session_id: str, *, timeout_s: float = 20) -> harness_host_pb2.Session:
    """Watch the sampler's HarnessHost until the Session has no active turn and no unsettled command."""
    async with asyncio.timeout(timeout_s):
        call = stub.harness_host.WatchSessions(harness_host_pb2.WatchSessionsRequest())
        try:
            async for response in call:
                session = response.upsert
                if session.session_id == session_id and not session.active_turn_id and not session.pending_commands:
                    return session
        finally:
            call.cancel()
    raise AssertionError("the sampler's Session watch ended")


async def submit_input(
    stub: SamplerTestClient, session_id: str, command_id: str, text: str, *, timeout_s: float | None = 10
) -> harness_host_pb2.SubmitInputResponse:
    """Admit one input and return its receipt without following the resulting turn."""
    request = harness_host_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text=text)
    return await stub.harness_host.SubmitInput(request, timeout=timeout_s)


# gazelle:include_dep @pypi//protobuf
