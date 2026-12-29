"""Real sampler fixtures; provider and service certificates are scripted boundaries."""

import asyncio
import json
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass, field
from itertools import count
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any, Self, override
from uuid import uuid4

import grpc
from google.protobuf import duration_pb2, json_format
from google.protobuf.message import Message
from python.runfiles import Runfiles

from agentplane.env.native.testing.model_endpoint import ModelEndpoint, ModelExchange
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI, SESSIONS_URI
from agentplane.postgres.background import runner_pb2
from agentplane.proto import backoff_pb2, event_pb2, identity_pb2, session_pb2
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.sampler import config_pb2
from agentplane.sampler.api import sampler_admin_pb2_grpc, sampler_pb2
from agentplane.sampler.testing_store import CommandSnapshot, Store
from agentplane.testing.go_process import GoProcess, GrpcHealth, WhileStopped, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.retry import assertion_attempts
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
    store: Store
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
        # The follow-up includes code-mode host startup and several executor RPCs.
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
    host: str,
    logs: Path,
    *,
    gateway: config_pb2.Gateway | None = None,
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
        service_callers=[SESSIONS_URI],
        admin_service_callers=[SESSIONS_URI],
        code_mode_host=host,
        executor_codex=codex_binary,
        logs=str(logs),
        history_target=history_target,
        history_tls=history_tls,
        gateway=gateway,
        insecure_localtest_direct_executor=(
            config_pb2.DirectExecutor(target=executor_target) if executor_target is not None else None
        ),
        max_live_sessions=2,
        # Tests assert on the requests the Code Mode host received.
        tool_budgets=config_pb2.ToolBudgets(
            foreground_yield_ms=30_000,
            background_yield_ms=300_000,
            view_image_bytes=32 << 20,
            prompt_image_input_bytes=1 << 30,
        ),
        buffer_limits=config_pb2.BufferLimits(
            code_mode_journal_queue_events=256, content_working_set_bytes=1 << 20, content_working_set_entries=1024
        ),
        journal_code_mode_frames=True,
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
async def go_sampler(
    config: config_pb2.Settings, directory: Path, database_url: str
) -> AsyncIterator[SamplerTestClient]:
    """Run the Go binary with a verified service-SVID application listener."""
    await asyncio.to_thread(directory.mkdir, parents=True, exist_ok=True)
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
        values["service_callers"] = [SESSIONS_URI]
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
        async with postgres_async_engine(database_url) as engine, AsyncExitStack() as processes:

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
            async with channel:
                yield SamplerTestClient(
                    harness_host=harness_host_pb2_grpc.HarnessHostStub(channel),
                    admin=sampler_admin_pb2_grpc.SamplerAdminServiceStub(channel),
                    store=Store(engine),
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


async def follow_until(
    stub: SamplerTestClient, session_id: str, matches: Callable[[event_pb2.Event], bool], *, timeout_s: float
) -> list[event_pb2.Event]:
    """Poll the local journal through the first event `matches` accepts; return every event seen."""
    events: list[event_pb2.Event] = []
    async with asyncio.timeout(timeout_s):
        async for event in _journal_events(stub, session_id):
            events.append(event)
            if matches(event):
                return events
    raise AssertionError("event stream ended before a matching event")


async def _journal_events(
    stub: SamplerTestClient, session_id: str, *, through: int | None = None
) -> AsyncIterator[event_pb2.Event]:
    """Read a contiguous prefix, polling for more entries only when following a live turn."""
    cursor = 0
    while through is None or cursor < through:
        limit = 256 if through is None else min(256, through - cursor)
        entries = await stub.store.events(session_id, cursor, limit=limit)
        if not entries:
            if through is not None:
                raise AssertionError(f"local journal ended at cursor {cursor} before snapshot cursor {through}")
            await asyncio.sleep(0.05)
            continue
        for entry in entries:
            if entry.cursor != cursor + 1:
                raise AssertionError(f"local journal cursor gap: expected {cursor + 1}, got {entry.cursor}")
            cursor = entry.cursor
            yield entry.event


async def recorded_events(stub: SamplerTestClient, session_id: str) -> list[event_pb2.Event]:
    """Read only events committed when the snapshot started."""
    async with asyncio.timeout(10):
        through = (await stub.store.get_session(session_id)).cursor
        return [event async for event in _journal_events(stub, session_id, through=through)]


async def turn_completed(
    stub: SamplerTestClient, session_id: str, turn_id: str, *, timeout_s: float = 15
) -> event_pb2.TurnCompleted:
    """Follow the Session's events until `turn_id` completes."""
    events = await follow_until(
        stub,
        session_id,
        lambda event: event.HasField("turn_completed") and event.turn_completed.turn_id == turn_id,
        timeout_s=timeout_s,
    )
    return events[-1].turn_completed


async def wait_for_command(
    store: Store, session_id: str, command_id: str, outcome: sampler_pb2.CommandOutcome, *, timeout_s: float = 10
) -> CommandSnapshot:
    """Poll the command until it records `outcome`."""

    async for attempt in assertion_attempts(timeout=timeout_s, interval=0.05, reraise=True):
        with attempt:
            command = await store.get_command(session_id, command_id)
            assert command.outcome == outcome, f"{command_id=} {outcome=} {command=}"
            return command
    raise AssertionError("No command read attempted")


@dataclass
class Turn:
    completed: event_pb2.TurnCompleted
    assistant_text: list[str] = field(default_factory=list)


async def follow_turn(stub: SamplerTestClient, session_id: str, turn_id: str, *, timeout_s: float) -> Turn:
    """The turn's completion and the assistant text it produced, ignoring every other turn's items."""
    texts: dict[str, str] = {}
    assistant_items: set[str] = set()
    active = False
    async with asyncio.timeout(timeout_s):
        async for event in _journal_events(stub, session_id):
            if event.HasField("turn_started"):
                active = event.turn_started.turn_id == turn_id
            if not active:
                continue
            if event.HasField("item_started") and event.item_started.kind == event_pb2.ITEM_KIND_ASSISTANT_TEXT:
                assistant_items.add(event.item_started.item_id)
            elif event.HasField("item_completed") and event.item_completed.HasField("text"):
                texts[event.item_completed.item_id] = event.item_completed.text
            elif event.HasField("turn_completed") and event.turn_completed.turn_id == turn_id:
                return Turn(
                    completed=event.turn_completed,
                    assistant_text=[text for item, text in texts.items() if item in assistant_items],
                )
    raise AssertionError(f"event stream ended before {turn_id=} completed")


async def change_model(
    stub: SamplerTestClient, session_id: str, *, command_id: str, model: str, timeout_s: float | None = 10
) -> harness_host_pb2.ChangeModelResponse:
    request = harness_host_pb2.ChangeModelRequest(session_id=session_id, command_id=command_id, model=model)
    return await stub.harness_host.ChangeModel(request, timeout=timeout_s)


async def change_reasoning_effort(
    stub: SamplerTestClient, session_id: str, *, command_id: str, effort: str
) -> harness_host_pb2.ChangeReasoningEffortResponse:
    request = harness_host_pb2.ChangeReasoningEffortRequest(session_id=session_id, command_id=command_id, effort=effort)
    return await stub.harness_host.ChangeReasoningEffort(request, timeout=10)


async def submit_input(
    stub: SamplerTestClient, session_id: str, command_id: str, text: str, *, timeout_s: float | None = 10
) -> harness_host_pb2.SubmitInputResponse:
    """Admit one input and return its receipt without following the resulting turn."""
    request = harness_host_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text=text)
    return await stub.harness_host.SubmitInput(request, timeout=timeout_s)


async def submit(stub: SamplerTestClient, session_id: str, command_id: str, text: str, *, timeout_s: float) -> Turn:
    """Submit one input and follow the turn it starts, which takes the command's ID."""
    await submit_input(stub, session_id, command_id, text)
    return await follow_turn(stub, session_id, command_id, timeout_s=timeout_s)


# gazelle:include_dep @pypi//protobuf
