"""The generated Runner client against the Go runner and both native harnesses."""

import asyncio
import shlex
from collections.abc import AsyncIterator, Callable
from dataclasses import replace
from pathlib import Path
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from more_itertools import one
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.runtime.execution import executor_pb2, executor_pb2_grpc
from agentplane.grpc.calls import ServiceError, dial
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.testing.go_service import wait_for_history_session, wait_for_history_snapshot
from agentplane.net.peertls.config import APP_URI, GATEWAY_SESSIONS_URI, HISTORY_SERVICE_URI
from agentplane.policy_controller.testing.fixtures import run_policy_controllers
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.proto import command_pb2, event_log_pb2, session_pb2
from agentplane.proto.identity_pb2 import Identity, SandboxDestination
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient, SandboxRunner
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2, session_dispatcher_pb2_grpc
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, accepted_session, admitted
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.scripted_model import ScriptedModel, Text
from testing.postgres import DatabaseNames

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/session_dispatcher:runner_client_fixtures
pytest_plugins = ("agentplane.session_dispatcher.runner_client_fixtures",)


@pytest.fixture
async def policy_controllers(
    api_server: KubernetesApiServer,
    tmp_path: Path,
    postgres_admin_url: str,
    database_names: DatabaseNames,
    history_certificate_crd: None,
) -> AsyncIterator[PolicyControllers]:
    async with run_policy_controllers(
        api_server,
        tmp_path,
        postgres_admin_url,
        database_names,
        workload_readers=frozenset({GATEWAY_SESSIONS_URI, HISTORY_SERVICE_URI}),
    ) as controllers:
        yield controllers


@pytest.fixture
def bootstrap(workspace: Path) -> str | None:
    """The Sandbox's bootstrap, which the runner runs before its first Session."""
    return f"printf B >> {shlex.quote(str(workspace / 'bootstrap-runs'))}"


@pytest.fixture
def config(config: RunnerTestConfig, bootstrap: str | None) -> RunnerTestConfig:
    return replace(config, launch=replace(config.launch, bootstrap=bootstrap))


@pytest.fixture
def remote(sandbox_control: SandboxControlClient, runner: RunningRunner) -> SandboxControlClient:
    """The app-authenticated Runner client routed through the deployed Go Gateway."""
    return sandbox_control


async def inspect(runner: SandboxRunner, session_id: str) -> harness_host_pb2.Session:
    return one(session for session in await runner.list_sessions() if session.session_id == session_id)


async def history_snapshot(runner: RunningRunner, session_id: str) -> session_pb2.Attached:
    return await runner.history_snapshot(session_id)


async def test_dispatcher_get_session_requires_workload_certificate(gateway_service: DispatcherProcess) -> None:
    request = session_dispatcher_pb2.GetSessionRequest(session_id=str(uuid4()))
    async with (
        dial(gateway_service.target, channel_credentials=gateway_service.service_credentials(APP_URI)) as app,
        dial(gateway_service.target, channel_credentials=gateway_service.channel_credentials()) as anonymous,
    ):
        with pytest.raises(grpc.aio.AioRpcError) as absent_session:
            await session_dispatcher_pb2_grpc.SessionDispatcherStub(app).GetSession(request, timeout=10)
        assert absent_session.value.code() == grpc.StatusCode.NOT_FOUND
        with pytest.raises(grpc.aio.AioRpcError) as unauthenticated:
            await session_dispatcher_pb2_grpc.SessionDispatcherStub(anonymous).GetSession(request, timeout=10)
        assert unauthenticated.value.code() == grpc.StatusCode.UNAUTHENTICATED


async def test_workload_listener_requires_svid_and_refuses_bearer(
    gateway_service: DispatcherProcess, sandbox: SandboxCluster, tmp_path: Path, api_server: KubernetesApiServer
) -> None:
    # A valid legacy App bearer must not substitute for the workload certificate.
    bearer = await api_server.workload_token(
        ServiceAccountRef(namespace="test-app-namespace", name="test-app"), ["test-dispatcher", "test-gateway"]
    )
    root_certificates = gateway_service.environment_service.ca_file.read_bytes()

    async def list_sessions(*, client_certificate: tuple[Path, Path] | None = None, token: str | None = None) -> None:
        private_key = certificate_chain = None
        if client_certificate is not None:
            certificate_chain = client_certificate[0].read_bytes()
            private_key = client_certificate[1].read_bytes()
        credentials = grpc.ssl_channel_credentials(
            root_certificates=root_certificates, private_key=private_key, certificate_chain=certificate_chain
        )
        async with grpc.aio.secure_channel(gateway_service.target, credentials) as channel:
            metadata = (("authorization", f"Bearer {token}"),) if token is not None else ()
            await session_dispatcher_pb2_grpc.SessionDispatcherStub(channel).ListSessions(
                session_dispatcher_pb2.ListSessionsRequest(), metadata=metadata, timeout=10
            )

    with pytest.raises(grpc.aio.AioRpcError) as bearer_rejected:
        await list_sessions(token=bearer)
    assert bearer_rejected.value.code() == grpc.StatusCode.UNAUTHENTICATED
    workload_tls = gateway_service.environment_service.issue_workload_tls(
        sandbox.environment_runtime_identity_uri, tmp_path / "mixed-workload-client"
    )
    assert workload_tls.cert_file is not None
    assert workload_tls.key_file is not None
    client_certificate = (Path(workload_tls.cert_file), Path(workload_tls.key_file))
    await list_sessions(client_certificate=client_certificate)
    with pytest.raises(grpc.aio.AioRpcError) as rejected:
        await list_sessions(client_certificate=client_certificate, token=bearer)
    assert rejected.value.code() == grpc.StatusCode.UNAUTHENTICATED


async def test_gateway_dispatches_sessions_and_environment_service_owns_runtime_receiver(
    gateway_service: DispatcherProcess,
    sandbox_control: SandboxControlClient,
    sandbox: SandboxCluster,
    runner: RunningRunner,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    """The live Dispatcher and Environments endpoints work; the retired Gateway RPCs do not."""
    await gateway_service.environment_service.wait_for_runner(sandbox_control, sandbox.destination)
    assert await sandbox_control.list_sessions(sandbox.destination) == []
    await session_dispatcher.unary(session_dispatcher.stub.ListSessions, session_dispatcher_pb2.ListSessionsRequest())

    async with grpc.aio.secure_channel(
        gateway_service.target, gateway_service.service_credentials("spiffe://agentplane/app")
    ) as runtime_channel:
        retired_inventory: grpc.aio.UnaryUnaryMultiCallable[bytes, bytes] = runtime_channel.unary_unary(
            "/agentplane.env.runtime.control.EnvironmentRuntime/ListSessions",
            request_serializer=lambda request: request,
            response_deserializer=lambda response: response,
        )
        with pytest.raises(grpc.aio.AioRpcError) as runtime_absent:
            await retired_inventory(b"", timeout=5)
    assert runtime_absent.value.code() == grpc.StatusCode.UNIMPLEMENTED

    async with grpc.aio.secure_channel(
        gateway_service.target, gateway_service.service_credentials("spiffe://agentplane/central-sampler")
    ) as executor_channel:
        with pytest.raises(grpc.aio.AioRpcError) as executor_absent:
            await executor_pb2_grpc.ExecutorStub(executor_channel).ReadProcess(
                executor_pb2.ReadProcessRequest(), timeout=5
            )
    assert executor_absent.value.code() == grpc.StatusCode.UNIMPLEMENTED


def _spec_at_target(spec: session_pb2.SessionSpec, target: SandboxDestination) -> session_pb2.SessionSpec:
    exact = session_pb2.SessionSpec()
    exact.CopyFrom(spec)
    if exact.placement.WhichOneof("kind") != "environment_hosted":
        raise ValueError("Native runner tests require an environment-hosted Session")
    exact.placement.environment_hosted.environment.name = target.target.name
    exact.placement.environment_hosted.environment.uid = target.target.uid
    return exact


def execution_identity(sandbox: SandboxCluster) -> Identity:
    return Identity(name=sandbox.execution_identity_name, uid=sandbox.execution_identity_uid)


async def create_session(
    dispatcher: SessionDispatcherClient,
    runner: SandboxRunner,
    *,
    identity: Identity,
    session_id: UUID,
    spec: session_pb2.SessionSpec,
    setup_script: str | None = None,
) -> harness_host_pb2.Session:
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=str(session_id),
            identity=identity,
            spec=_spec_at_target(spec, runner.destination),
            setup_script=setup_script,
        ),
    )
    await accepted_session(dispatcher, session_id)
    return await inspect(runner, str(session_id))


async def rejected_opening(
    dispatcher: SessionDispatcherClient, spec: session_pb2.SessionSpec, *, identity: Identity
) -> None:
    session_id = str(uuid4())
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(session_id=session_id, identity=identity, spec=spec),
    )
    # Native validation is a delivery outcome after durable Dispatcher admission.
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            session = await dispatcher.get_session(session_id)
            assert (
                session.status.materialization == session_dispatcher_pb2.SessionStatus.SESSION_MATERIALIZATION_FAILED
            ), session


async def submit_input(
    dispatcher: SessionDispatcherClient, destination: SandboxDestination, session_id: str, command: command_pb2.Command
) -> event_log_pb2.EventEntry:
    assert command.WhichOneof("operation") == "submit_input"
    dispatch = await dispatcher.submit_input(
        session_id, command.command_id, destination.target.name, destination.target.uid, command.submit_input.text
    )
    return (await admitted(dispatcher, dispatch)).admission


async def complete_turn(
    dispatcher: SessionDispatcherClient,
    local: RunningRunner,
    destination: SandboxDestination,
    model: ScriptedModel,
    session_id: str,
    command_id: str,
) -> list[event_log_pb2.EventEntry]:
    command = command_pb2.Command(command_id=command_id, submit_input=command_pb2.SubmitInput(text="Reply: GRPC_OK"))
    receipt = await submit_input(dispatcher, destination, session_id, command)
    assert receipt.event.command_admitted.command == command
    assert receipt.origin.source_id
    assert receipt.origin.sequence > 0
    # Neither admission nor exact receipt replay waits for model completion.
    assert await submit_input(dispatcher, destination, session_id, command) == receipt
    request = await model.request()
    assert launches.PLATFORM_INSTRUCTIONS in request.system_text
    assert "Test task guidance." in request.system_text
    assert f"Your Session ID is: {session_id}" in request.system_text
    assert destination.target.uid not in request.system_text
    await model.reply(request, Text("GRPC_OK"))
    entries = await wait_for_entries(
        local, session_id, receipt.cursor - 1, lambda rows: any(events.turn_completed(row) for row in rows)
    )
    assert events.of_kind(entries, "command_admitted") == [receipt]
    assert any(
        command.command_id in e.event.harness_user_message_confirmed.origin_command_ids
        for e in events.of_kind(entries, "harness_user_message_confirmed")
    )
    return entries


async def wait_for_entries(
    runner: RunningRunner, session_id: str, after: int, complete: Callable[[list[event_log_pb2.EventEntry]], bool]
) -> list[event_log_pb2.EventEntry]:
    """Wait for committed entries through History's authenticated reader and change watch."""
    entries: list[event_log_pb2.EventEntry] = []
    cursor = after
    watch = None
    try:
        async with asyncio.timeout(20):
            while True:
                try:
                    current = await runner.history.read_session_events(session_id, after_cursor=0, limit=1)
                except ServiceError as error:
                    if error.code != grpc.StatusCode.NOT_FOUND:
                        raise
                    await wait_for_history_session(runner.history, session_id)
                    continue
                # A control response can name an admission cursor before History commits it.
                # Start the raw watch from the current History prefix and filter older events below.
                cursor = min(cursor, current.last_cursor)
                new_entries = await runner.history_entries(session_id, cursor)
                entries.extend(entry for entry in new_entries if entry.cursor > after)
                if complete(entries):
                    return entries
                if new_entries:
                    cursor = new_entries[-1].cursor
                if watch is None:
                    watch = runner.history.follow_session(session_id=session_id, after_cursor=cursor)
                try:
                    changed = await anext(watch)
                except StopAsyncIteration:
                    await watch.aclose()
                    watch = None
                    continue
                if changed.HasField("reconnect_required"):
                    await watch.aclose()
                    watch = None
                    continue
                if changed.HasField("caught_up") and changed.through_cursor <= cursor:
                    continue
    finally:
        if watch is not None:
            await watch.aclose()


async def test_launch_delivery_and_restart_preserve_evidence_and_configuration(
    remote: SandboxControlClient,
    session_dispatcher: SessionDispatcherClient,
    sandbox: SandboxCluster,
    gateway_service: DispatcherProcess,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    workspace: Path,
    runner: RunningRunner,
) -> None:
    bootstrap_marker = workspace / "bootstrap-runs"
    setup_marker = workspace / "setup-runs"
    spec.instructions = "Test task guidance."
    launch_spec = session_pb2.SessionSpec()
    launch_spec.CopyFrom(spec)
    setup_started_marker = workspace / "setup-started"
    setup_release_marker = workspace / "setup-release"
    setup_script = (
        f"printf started > {shlex.quote(str(setup_started_marker))}; "
        f"while [ ! -e {shlex.quote(str(setup_release_marker))} ]; do sleep 0.01; done; "
        f"printf S >> {shlex.quote(str(setup_marker))}"
    )
    destination = remote.runner(sandbox.destination)
    requested = uuid4()
    created = await create_session(
        session_dispatcher,
        destination,
        identity=execution_identity(sandbox),
        session_id=requested,
        spec=launch_spec,
        setup_script=setup_script,
    )
    session = created.session_id
    assert not (await destination.status()).processes
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(15), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            assert setup_started_marker.exists()
    opened = await inspect(destination, session)
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_RUNNING
    status = await destination.status()
    assert not status.processes
    assert opened.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    setup_release_marker.touch()
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(15), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            opened = await inspect(destination, session)
            assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    # Setup completion and the first History announcement are independent wakeups.
    await wait_for_history_session(runner.history, session)
    attached = await wait_for_history_snapshot(runner.history, session, timeout_s=10)
    assert session in attached.spec.instructions
    assert (
        await create_session(
            session_dispatcher,
            destination,
            identity=execution_identity(sandbox),
            session_id=requested,
            spec=launch_spec,
            setup_script=setup_script,
        )
    ).session_id == session
    assert (await history_snapshot(runner, session)).spec == attached.spec
    assert (await inspect(destination, session)).environment_hosted.setup == session_pb2.SETUP_STATE_SUCCEEDED
    # Dispatcher refuses a retry whose spec differs from the recorded opening.
    different_spec = session_pb2.SessionSpec()
    different_spec.CopyFrom(launch_spec)
    different_spec.instructions = "Different task"
    with pytest.raises(ServiceError) as refused:
        await create_session(
            session_dispatcher,
            destination,
            identity=execution_identity(sandbox),
            session_id=requested,
            spec=different_spec,
            setup_script=setup_script,
        )
    assert refused.value.code == grpc.StatusCode.ALREADY_EXISTS
    assert bootstrap_marker.read_text() == "B"
    assert setup_marker.read_text() == "S"
    status = await destination.status()
    assert not status.processes
    dormant = await inspect(destination, session)
    assert dormant.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    entries = await complete_turn(session_dispatcher, runner, sandbox.destination, model, session, "grpc-notice")
    (started,) = events.of_kind(entries, "harness_started")
    assert not started.event.harness_started.resumed
    active = await destination.status()
    assert len(active.processes) == 1
    assert session in active.processes[0].assigned_session_ids
    active_session = await inspect(destination, session)
    assert active_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    await runner.restart()
    await gateway_service.environment_service.wait_for_runner(remote, sandbox.destination)
    stopped_entries = await wait_for_entries(
        runner, session, entries[-1].cursor, lambda tail: any(events.kind(entry) == "harness_exited" for entry in tail)
    )
    stopped_host_session = await inspect(destination, session)
    assert stopped_host_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
    stopped = await destination.status()
    assert not stopped.processes
    stopped_snapshot = await history_snapshot(runner, session)
    assert stopped_snapshot.spec == attached.spec
    assert stopped_snapshot.last_cursor >= stopped_entries[-1].cursor
    resumed_entries = await complete_turn(
        session_dispatcher, runner, sandbox.destination, model, session, "grpc-resumed"
    )
    destination = remote.runner(sandbox.destination)
    resumed_starts = events.of_kind(resumed_entries, "harness_started")
    assert len(resumed_starts) == 1
    assert resumed_starts[0].event.harness_started.resumed
    resumed = await destination.status()
    assert len(resumed.processes) == 1
    assert session in resumed.processes[0].assigned_session_ids
    resumed_host_session = await inspect(destination, session)
    assert resumed_host_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
    resumed_snapshot = await history_snapshot(runner, session)
    assert resumed_snapshot.spec == attached.spec
    assert resumed_snapshot.last_cursor >= resumed_entries[-1].cursor
    invalid_spec = session_pb2.SessionSpec()
    invalid_spec.CopyFrom(launch_spec)
    invalid_spec.model = ""
    invalid_spec.placement.environment_hosted.environment.name = sandbox.destination.target.name
    invalid_spec.placement.environment_hosted.environment.uid = sandbox.destination.target.uid
    await rejected_opening(session_dispatcher, invalid_spec, identity=execution_identity(sandbox))
    assert [summary.session_id for summary in await destination.list_sessions()] == [session]
    assert bootstrap_marker.read_text() == "B"
    assert setup_marker.read_text() == "S"


async def test_direct_gateway_command_cannot_create_a_session(
    remote: SandboxControlClient, sandbox: SandboxCluster
) -> None:
    with pytest.raises(ServiceError) as commanded:
        await remote.harness_host_unary(
            sandbox.destination,
            lambda stub: stub.SubmitInput,
            harness_host_pb2.SubmitInputRequest(
                session_id=str(uuid4()), command_id="unknown-notice", text="no creation"
            ),
        )
    assert commanded.value.code == grpc.StatusCode.PERMISSION_DENIED
    assert not await remote.list_sessions(sandbox.destination)


async def test_failed_setup_reports_command_failure(
    remote: SandboxControlClient,
    sandbox: SandboxCluster,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    destination = remote.runner(sandbox.destination)
    created = await create_session(
        session_dispatcher,
        destination,
        identity=execution_identity(sandbox),
        session_id=uuid4(),
        spec=spec,
        setup_script="exit 42",
    )
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(15), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            opened = await inspect(destination, created.session_id)
            assert opened.environment_hosted.setup != session_pb2.SETUP_STATE_RUNNING
    assert opened.environment_hosted.setup == session_pb2.SETUP_STATE_FAILED
    receipt = await submit_input(
        session_dispatcher,
        sandbox.destination,
        created.session_id,
        command_pb2.Command(command_id="after-failed-setup", submit_input=command_pb2.SubmitInput(text="not run")),
    )
    assert receipt.event.HasField("command_admitted")
    failures = await wait_for_entries(
        runner,
        created.session_id,
        receipt.cursor,
        lambda entries: any(events.kind(entry) == "command_failed" for entry in entries),
    )
    (failure,) = [entry for entry in failures if events.kind(entry) == "command_failed"]
    assert failure.event.command_failed.command_id == "after-failed-setup"
    assert "setup" in failure.event.command_failed.reason


async def test_invalid_launch_never_creates(
    remote: SandboxControlClient, sandbox: SandboxCluster, session_dispatcher: SessionDispatcherClient
) -> None:
    runner = remote.runner(sandbox.destination)
    invalid_specs = [
        session_pb2.SessionSpec(),
        session_pb2.SessionSpec(
            placement=session_pb2.SessionPlacement(
                environment_hosted=session_pb2.EnvironmentHostedPlacement(
                    environment=session_pb2.ExactEnvironment(), harness=session_pb2.HARNESS_CODEX
                )
            ),
            model="m",
        ),
    ]
    for invalid in invalid_specs:
        with pytest.raises(ServiceError) as refused:
            await session_dispatcher.unary(
                session_dispatcher.stub.CreateSession,
                session_dispatcher_pb2.CreateSessionRequest(
                    session_id=str(uuid4()), identity=execution_identity(sandbox), spec=invalid
                ),
            )
        assert refused.value.code == grpc.StatusCode.INVALID_ARGUMENT
    assert not await runner.list_sessions()


@pytest.mark.parametrize("bootstrap", ["exit 42"])
async def test_failed_bootstrap_reports_failure_when_input_arrives(
    remote: SandboxControlClient,
    sandbox: SandboxCluster,
    runner: RunningRunner,
    spec: session_pb2.SessionSpec,
    session_dispatcher: SessionDispatcherClient,
) -> None:
    destination = remote.runner(sandbox.destination)
    opened = await create_session(
        session_dispatcher, destination, identity=execution_identity(sandbox), session_id=uuid4(), spec=spec
    )
    status = await destination.status()
    assert not status.processes
    host_session = await inspect(destination, opened.session_id)
    assert host_session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED

    admission = await submit_input(
        session_dispatcher,
        sandbox.destination,
        opened.session_id,
        command_pb2.Command(command_id="after-failed-bootstrap", submit_input=command_pb2.SubmitInput(text="not run")),
    )
    entries = await wait_for_entries(
        runner,
        opened.session_id,
        admission.cursor,
        lambda tail: (
            any(events.kind(entry) == "harness_launch_failed" for entry in tail)
            and any(events.kind(entry) == "command_failed" for entry in tail)
        ),
    )
    (launch_failure,) = [entry for entry in entries if events.kind(entry) == "harness_launch_failed"]
    (command_failure,) = [entry for entry in entries if events.kind(entry) == "command_failed"]
    assert "bootstrap failed" in launch_failure.event.harness_launch_failed.reason
    assert command_failure.event.command_failed.command_id == "after-failed-bootstrap"
    assert not (await destination.status()).processes
    assert {row.session_id for row in await destination.list_sessions()} == {opened.session_id}


if __name__ == "__main__":
    pytest_bazel.main()
