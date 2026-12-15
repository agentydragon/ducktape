"""Real sampler fixtures; provider and service certificates are scripted boundaries."""

import asyncio
import json
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any, Self, override
from uuid import uuid4

import grpc
from pydantic import SecretStr
from python.runfiles import Runfiles
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.native.testing.model_endpoint import ModelEndpoint, ModelExchange
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI, GATEWAY_SESSIONS_URI, ClientTLS, ServerTLSListener
from agentplane.proto import event_pb2, identity_pb2, session_pb2
from agentplane.sampler.api import sampler_admin_pb2, sampler_admin_pb2_grpc, sampler_pb2
from agentplane.sampler.settings import AuthConfig, ConnectionConfig, ModelConfig, ResponsesConfig, Settings
from agentplane.sampler.testing_store import Store
from agentplane.testing.go_process import GrpcHealth, go_process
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
    admin: sampler_admin_pb2_grpc.SamplerAdminAsyncStub
    store: Store
    target: str
    client_tls: ClientTLS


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
    database_url: str,
    endpoint: str,
    executor_target: str | None,
    codex_binary: str,
    host: str,
    logs: Path,
    *,
    gateway_target: str | None = None,
    gateway_tls: ClientTLS | None = None,
    history_target: str | None = None,
    history_tls: ClientTLS | None = None,
) -> Settings:
    return Settings(
        environment_namespace="test",
        database_url=database_url,
        listen_tls=ServerTLSListener(
            listen="127.0.0.1:0",
            cert_file=Path("/fixture/tls.crt"),
            key_file=Path("/fixture/tls.key"),
            client_ca_file=Path("/fixture/ca.crt"),
        ),
        connections={
            "provider": ConnectionConfig(
                base_url=endpoint, auth=AuthConfig(type="bearer", credential=SecretStr("test-key"))
            )
        },
        models={
            "test-model": ModelConfig(
                connection="provider",
                provider_model="test-model",
                reasoning_efforts={"", "high"},
                api="responses",
                responses=ResponsesConfig(dialect="lite"),
                exec_encoding="freeform",
            ),
            "second-model": ModelConfig(
                connection="provider",
                provider_model="second-model",
                reasoning_efforts={"", "high"},
                api="responses",
                responses=ResponsesConfig(dialect="lite"),
                exec_encoding="freeform",
            ),
        },
        platform_instructions="Fixture Agentplane guidance.",
        service_callers=[GATEWAY_SESSIONS_URI],
        admin_service_callers=[GATEWAY_SESSIONS_URI],
        code_mode_host=Path(host),
        executor_codex=codex_binary,
        logs=logs,
        history_target=history_target,
        history_tls=history_tls,
        gateway_target=gateway_target,
        gateway_tls=gateway_tls,
        direct_executor_target=executor_target,
        direct_executor_insecure_localtest=executor_target is not None,
        max_live_sessions=2,
        rpc_timeout_seconds=10,
        lease_seconds=60,
    )


def create_request(cwd: Path) -> harness_host_pb2.CreateSessionRequest:
    return harness_host_pb2.CreateSessionRequest(
        session_id=SESSION_ID,
        spec=session_pb2.SessionSpec(
            placement=session_pb2.SessionPlacement(
                central_sampler_v1=session_pb2.CentralSamplerV1Placement(
                    executor_environment=session_pb2.ExactEnvironment(name="test-sandbox", uid="test-sandbox-uid")
                )
            ),
            cwd=str(cwd),
            model="test-model",
        ),
        execution_identity=identity_pb2.Identity(name="test-identity", uid="test-identity-uid"),
    )


@asynccontextmanager
async def go_sampler(config: Settings, directory: Path) -> AsyncIterator[SamplerTestClient]:
    """Run the Go binary with a verified service-SVID application listener."""
    await asyncio.to_thread(directory.mkdir, parents=True, exist_ok=True)
    binary = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/sampler/cmd/main_bin_/main_bin"
    if config.database_url is None:
        raise ValueError("system-test sampler settings require database_url")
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
        client_cert, client_key = issue_workload_leaf(ca, GATEWAY_SESSIONS_URI, client_directory, dns_name="localhost")
        client_credentials = grpc.ssl_channel_credentials(
            root_certificates=ca.cert_pem,
            private_key=client_key.read_bytes(),
            certificate_chain=client_cert.read_bytes(),
        )
        fd = bound.socket.fileno()
        values = config.model_dump(mode="json", exclude_none=True)
        values["database_url"] = go_postgres_url(config.database_url)
        values["health_listen"] = f"fd:{health_fd}"
        values["listen_tls"] = {
            "listen": f"fd:{fd}",
            "cert_file": str(server_cert),
            "key_file": str(server_key),
            "client_ca_file": str(ca_file),
        }
        values["service_callers"] = [GATEWAY_SESSIONS_URI]
        for index, (connection, connection_config) in enumerate(config.connections.items()):
            credential = connection_config.auth.credential
            if credential is not None:
                # Configs are undeclared test outputs; credential contents must never be uploaded.
                token_path = Path(credentials_directory) / f"provider-{index}.token"
                token_path.write_text(credential.get_secret_value())
                token_path.chmod(0o600)
                auth = values["connections"][connection]["auth"]
                auth.pop("credential", None)
                auth["credential_file"] = str(token_path)
        config_path = directory / "sampler-config.json"
        config_path.write_text(json.dumps(values))
        async with (
            postgres_async_engine(config.database_url) as engine,
            go_process(
                binary,
                env={"AGENTPLANE_CENTRAL_SAMPLER_CONFIG": str(config_path)},
                stderr=directory / "sampler.log",
                readiness=GrpcHealth(port=health_port),
                # After TERM the sampler lets a turn still waiting on its provider drain, then cleans up,
                # within shutdown_budget_seconds; a shorter grace reports that drain as a hang.
                grace_s=config.shutdown_budget_seconds,
                pass_fds=(fd, health_fd),
            ),
        ):
            target = f"localhost:{bound.port}"
            channel = grpc.aio.secure_channel(target, client_credentials)
            async with channel:
                yield SamplerTestClient(
                    harness_host=harness_host_pb2_grpc.HarnessHostStub(channel),
                    admin=sampler_admin_pb2_grpc.SamplerAdminStub(channel),
                    store=Store(engine),
                    target=target,
                    client_tls=ClientTLS(
                        ca_file=ca_file,
                        server_uri=CENTRAL_SAMPLER_URI,
                        cert_file=client_cert,
                        key_file=client_key,
                        client_uri=GATEWAY_SESSIONS_URI,
                    ),
                )


@asynccontextmanager
async def service(config: Settings) -> AsyncIterator[SamplerTestClient]:
    async with go_sampler(config, config.logs / ("go-sampler-" + uuid4().hex)) as stub:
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


async def assert_provider_request(
    stub: SamplerTestClient, request: sampler_admin_pb2.ReadProviderRequestRequest, expected: dict[str, Any]
) -> sampler_admin_pb2.ReadProviderRequestMetadata:
    """The admin stream reconstructs the provider's request without its credentials."""
    frames = [frame async for frame in stub.admin.ReadProviderRequest(request, timeout=10)]
    assert frames
    assert frames[0].HasField("metadata")
    metadata = frames[0].metadata
    assert metadata.request_id == request.request_id
    assert {"authorization", "x-api-key"}.isdisjoint(name.lower() for name in metadata.headers)
    assert all(frame.HasField("body_chunk") for frame in frames[1:])
    assert json.loads(b"".join(frame.body_chunk for frame in frames[1:])) == expected
    return metadata


async def wait_for_command(
    stub: SamplerTestClient,
    session_id: str,
    command_id: str,
    outcome: sampler_pb2.CommandOutcome,
    *,
    timeout_s: float = 10,
) -> sampler_admin_pb2.GetCommandResponse:
    """Poll the command until it records `outcome`."""

    async def read_command() -> sampler_admin_pb2.GetCommandResponse:
        command = await stub.admin.GetCommand(
            sampler_admin_pb2.GetCommandRequest(session_id=session_id, command_id=command_id), timeout=10
        )
        assert command.outcome == outcome, f"{command_id=} {outcome=} {command=}"
        return command

    return await AsyncRetrying(
        stop=stop_after_delay(timeout_s),
        wait=wait_fixed(0.05),
        retry=retry_if_exception_type(AssertionError),
        reraise=True,
    )(read_command)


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
