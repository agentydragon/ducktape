"""Bounded contract pilot: real Gateway, Runtime, History and durable stores."""

import asyncio
import os
import shutil
from collections.abc import Awaitable, Callable
from contextlib import aclosing
from pathlib import Path
from uuid import uuid4

import grpc
import pytest
import pytest_bazel
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.env.config import EnvironmentRuntimeControl
from agentplane.env.e2e.testing import events
from agentplane.env.e2e.testing.claude_transcript import wait_for_claude_transcript
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.process_fixtures import RunnerProcess
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.client import HistoryServiceClient
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls.config import MTLS
from agentplane.proto import event_log_pb2, identity_pb2, session_pb2
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, accepted_session, admitted
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.testing.scripted_model import ScriptedModel, Text

# gazelle:include_dep @pypi//protobuf


async def recorded(
    history: GoHistoryService,
    session_id: str,
    after: int,
    predicate: Callable[[event_log_pb2.EventEntry], bool] = events.turn_completed,
) -> list[event_log_pb2.EventEntry]:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(20), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            entries = list(
                (await history.reader.read_session_events(session_id, after_cursor=after, limit=1000)).entries
            )
            assert any(predicate(entry) for entry in entries)
            return entries
    raise AssertionError("History did not commit turn completion")


async def test_runtime_transport_outage_retains_history_and_accepts_next_input(
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    config: RunnerTestConfig,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    remote = gateway_service.environment_runtime_client(request_timeout_s=2)
    session_id = uuid4()
    process = await start_runtime()
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=str(session_id), spec=spec, identity=sandbox.execution_identity
        ),
    )
    await accepted_session(dispatcher, session_id)
    first_id = str(uuid4())
    first = await dispatcher.submit_input(str(session_id), first_id, sandbox.name, sandbox.uid, "Reply FIRST")
    first_receipt = (await admitted(dispatcher, first)).admission
    await model.reply(await model.request(), Text("FIRST"))
    before = await recorded(history_service, str(session_id), first_receipt.cursor - 1)

    # Remove the real Runtime listener. Retained History is independent of it.
    await process.stop()
    with pytest.raises(ServiceError) as unavailable:
        await remote.list_sessions(sandbox.destination)
    assert unavailable.value.code == grpc.StatusCode.UNAVAILABLE
    # Shutdown may append later harness events; the captured prefix must remain exact.
    retained = await history_service.reader.read_session_events(
        str(session_id), after_cursor=first_receipt.cursor - 1, limit=len(before)
    )
    assert list(retained.entries) == before

    if os.environ.get("NATIVE_CONTRACT_DISCARD_RUNTIME_JOURNAL") == "1":
        shutil.rmtree(config.state_dir)
    await start_runtime()
    assert str(session_id) in {row.session_id for row in await remote.list_sessions(sandbox.destination)}
    # This is Dispatcher receipt replay; the separate native admission case bypasses it.
    replay = await dispatcher.submit_input(str(session_id), first_id, sandbox.name, sandbox.uid, "Reply FIRST")
    assert (await admitted(dispatcher, replay)).admission == first_receipt
    second_id = str(uuid4())
    second = await dispatcher.submit_input(str(session_id), second_id, sandbox.name, sandbox.uid, "Reply SECOND")
    second_receipt = (await admitted(dispatcher, second)).admission
    await model.reply(await model.request(), Text("SECOND"))
    after = await recorded(history_service, str(session_id), second_receipt.cursor - 1)
    all_entries = list((await history_service.reader.read_session_events(str(session_id), limit=1000)).entries)
    assert [
        row.event.command_admitted.command.command_id for row in events.of_kind(all_entries, "command_admitted")
    ] == [first_id, second_id]
    assert len(events.of_kind(all_entries, "turn_completed")) == 2
    assert any(events.turn_completed(entry) for entry in after)


async def create_session(
    dispatcher: SessionDispatcherClient, spec: session_pb2.SessionSpec, identity: identity_pb2.Identity
) -> str:
    session_id = uuid4()
    await dispatcher.unary(
        dispatcher.stub.CreateSession,
        session_dispatcher_pb2.CreateSessionRequest(session_id=str(session_id), spec=spec, identity=identity),
    )
    await accepted_session(dispatcher, session_id)
    return str(session_id)


async def runtime_ready(remote: SandboxControlClient, sandbox: SandboxCluster, session_id: str) -> None:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(20), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            sessions = await remote.list_sessions(sandbox.destination)
            session = next(row for row in sessions if row.session_id == session_id)
            assert session.WhichOneof("host") == "environment_hosted", session
            host = session.environment_hosted
            assert host.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED, session
            assert host.setup in {session_pb2.SETUP_STATE_NOT_REQUIRED, session_pb2.SETUP_STATE_SUCCEEDED}, session


async def test_runtime_admission_is_idempotent_after_restart_without_dispatcher_replay(
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    process = await start_runtime()
    session_id = await create_session(dispatcher, spec, sandbox.execution_identity)
    remote = gateway_service.environment_runtime_client("spiffe://agentplane/sessions")
    command_id = str(uuid4())
    request = harness_host_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text="Reply ORIGINAL")
    with pytest.raises(ServiceError) as unauthorized:
        await gateway_service.environment_runtime_client().harness_host_unary(
            sandbox.destination, lambda host: host.SubmitInput, request
        )
    assert unauthorized.value.code == grpc.StatusCode.PERMISSION_DENIED
    # Both calls reach HarnessHost. No Dispatcher SubmitInput row can answer them.
    first = await remote.harness_host_unary(sandbox.destination, lambda host: host.SubmitInput, request)
    duplicate = await remote.harness_host_unary(sandbox.destination, lambda host: host.SubmitInput, request)
    assert duplicate.admission == first.admission
    await model.reply(await model.request(), Text("ORIGINAL"))
    await recorded(history_service, session_id, first.admission.cursor - 1)
    await process.stop()
    await start_runtime()
    replay = await remote.harness_host_unary(sandbox.destination, lambda host: host.SubmitInput, request)
    assert replay.admission == first.admission
    with pytest.raises(ServiceError) as payload_collision:
        await remote.harness_host_unary(
            sandbox.destination,
            lambda host: host.SubmitInput,
            harness_host_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text="DIFFERENT"),
        )
    assert payload_collision.value.code == grpc.StatusCode.ALREADY_EXISTS
    with pytest.raises(ServiceError) as operation_collision:
        await remote.harness_host_unary(
            sandbox.destination,
            lambda host: host.ChangeModel,
            harness_host_pb2.ChangeModelRequest(session_id=session_id, command_id=command_id, model="DIFFERENT"),
        )
    assert operation_collision.value.code == grpc.StatusCode.ALREADY_EXISTS
    next_id = str(uuid4())
    next_dispatch = await dispatcher.submit_input(session_id, next_id, sandbox.name, sandbox.uid, "Reply NEXT")
    next_admission = (await admitted(dispatcher, next_dispatch)).admission
    next_request = await model.request()
    assert next_request.user_texts == ["Reply ORIGINAL", "Reply NEXT"]
    await model.reply(next_request, Text("NEXT"))
    await recorded(history_service, session_id, next_admission.cursor - 1)
    entries = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
    assert [row.event.command_admitted.command.command_id for row in events.of_kind(entries, "command_admitted")] == [
        command_id,
        next_id,
    ]
    assert len(events.of_kind(entries, "turn_completed")) == 2
    events.assert_contiguous(entries)


async def test_active_runtime_crash_preserves_history_and_does_not_resubmit_the_turn(
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    config: RunnerTestConfig,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    process = await start_runtime()
    session_id = await create_session(dispatcher, spec, sandbox.execution_identity)
    seed_id, active_id, next_id = (str(uuid4()) for _ in range(3))
    seed = await dispatcher.submit_input(session_id, seed_id, sandbox.name, sandbox.uid, "Reply SEED")
    seed_receipt = (await admitted(dispatcher, seed)).admission
    await model.reply(await model.request(), Text("SEED"))
    seed_entries = await recorded(history_service, session_id, seed_receipt.cursor - 1)
    await wait_for_claude_transcript(spec, session_id, seed_entries, config.state_dir, "SEED")
    active = await dispatcher.submit_input(session_id, active_id, sandbox.name, sandbox.uid, "Reply ACTIVE")
    active_receipt = (await admitted(dispatcher, active)).admission
    active_request = await model.request()
    assert active_request.user_texts[-1] == "Reply ACTIVE"
    await model.hold(active_request)
    active_entries = await recorded(
        history_service, session_id, active_receipt.cursor - 1, events.is_kind("harness_user_message_confirmed")
    )
    retained = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
    active_turn = events.of_kind(active_entries, "harness_user_message_confirmed")[
        -1
    ].event.harness_user_message_confirmed.turn_id
    harness_pids = [row.event.harness_started.pid for row in events.of_kind(retained, "harness_started")]
    assert harness_pids
    await process.crash(harness_pids)
    # Pending harness events may commit between the snapshot and SIGKILL.
    after_crash = await history_service.reader.read_session_events(session_id, limit=len(retained))
    assert list(after_crash.entries) == retained
    await start_runtime()
    remote = gateway_service.environment_runtime_client()
    await runtime_ready(remote, sandbox, session_id)
    recovered = await recorded(
        history_service,
        session_id,
        retained[-1].cursor,
        lambda row: (
            events.kind(row) == "conversation_reconciled" and row.event.conversation_reconciled.turn_id == active_turn
        ),
    )
    assert events.of_kind(recovered, "harness_lost")
    fresh = await dispatcher.submit_input(session_id, next_id, sandbox.name, sandbox.uid, "Reply NEXT")
    fresh_receipt = (await admitted(dispatcher, fresh)).admission
    fresh_request = await model.request()
    assert fresh_request.user_texts[-1] == "Reply NEXT"
    await model.reply(fresh_request, Text("NEXT"))
    await recorded(history_service, session_id, fresh_receipt.cursor - 1)
    entries = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
    assert entries[: len(retained)] == retained
    assert [row.event.command_admitted.command.command_id for row in events.of_kind(entries, "command_admitted")] == [
        seed_id,
        active_id,
        next_id,
    ]
    confirmations = [
        command_id
        for row in events.of_kind(entries, "harness_user_message_confirmed")
        for command_id in row.event.harness_user_message_confirmed.origin_command_ids
    ]
    assert confirmations == [seed_id, active_id, next_id]
    assert len(events.of_kind(entries, "turn_completed")) == 3
    assert events.of_kind(entries, "harness_started")[-1].event.harness_started.resumed
    assert model.request_count == 3
    events.assert_contiguous(entries)


async def test_history_outage_replays_the_runtime_journal_and_resumes_the_reader_cursor(
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    await start_runtime()
    session_id = await create_session(dispatcher, spec, sandbox.execution_identity)
    first_id, second_id = (str(uuid4()) for _ in range(2))
    first = await dispatcher.submit_input(session_id, first_id, sandbox.name, sandbox.uid, "Reply FIRST")
    first_receipt = (await admitted(dispatcher, first)).admission
    await model.reply(await model.request(), Text("FIRST"))
    await recorded(history_service, session_id, first_receipt.cursor - 1)
    prefix = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
    second = await dispatcher.submit_input(session_id, second_id, sandbox.name, sandbox.uid, "Reply OFFLINE")
    second_receipt = (await admitted(dispatcher, second)).admission
    request = await model.request()
    remote = gateway_service.environment_runtime_client()
    async with HistoryServiceClient(
        history_service.read_target,
        request_timeout_s=0.5,
        channel_credentials=history_service.reader.channel_credentials,
    ) as reader:
        with history_service.process.paused():
            with pytest.raises(TimeoutError):
                await reader.read_session_events(session_id)
            await model.reply(request, Text("OFFLINE"))
            # Observe completion at Runtime while History cannot serve or acknowledge it.
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(20),
                wait=wait_fixed(0.05),
                retry=retry_if_exception_type(AssertionError),
                reraise=True,
            ):
                with attempt:
                    sessions = await remote.list_sessions(sandbox.destination)
                    session = next(row for row in sessions if row.session_id == session_id)
                    assert not session.active_turn_id
                    assert session.pending_commands == 0
                    assert session.environment_hosted.setup != session_pb2.SETUP_STATE_RUNNING
                    assert session.environment_hosted.harness.state != harness_host_pb2.HarnessAttachment.STATE_STARTING
        await recorded(history_service, session_id, second_receipt.cursor - 1)
        resumed: list[event_log_pb2.EventEntry] = []
        async with (
            asyncio.timeout(20),
            aclosing(reader.follow_session(session_id, after_cursor=prefix[-1].cursor)) as stream,
        ):
            async for frame in stream:
                if frame.HasField("entries"):
                    resumed.extend(frame.entries.entries)
                if frame.HasField("caught_up"):
                    break
        complete = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
        assert [*prefix, *resumed] == complete
        assert [
            row.event.command_admitted.command.command_id for row in events.of_kind(complete, "command_admitted")
        ] == [first_id, second_id]
        assert len(events.of_kind(complete, "turn_completed")) == 2
        events.assert_contiguous(complete)

        third_id = str(uuid4())
        third = await dispatcher.submit_input(session_id, third_id, sandbox.name, sandbox.uid, "Reply AFTER HISTORY")
        third_receipt = (await admitted(dispatcher, third)).admission
        next_request = await model.request()
        assert next_request.user_texts == ["Reply FIRST", "Reply OFFLINE", "Reply AFTER HISTORY"]
        await model.reply(next_request, Text("AFTER HISTORY"))
        await recorded(history_service, session_id, third_receipt.cursor - 1)

    final_entries = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
    assert [*prefix, *resumed] == complete
    assert [
        row.event.command_admitted.command.command_id for row in events.of_kind(final_entries, "command_admitted")
    ] == [first_id, second_id, third_id]
    assert len(events.of_kind(final_entries, "turn_completed")) == 3
    assert model.request_count == 3
    events.assert_contiguous(final_entries)


async def test_workload_reads_the_live_session_after_history_restarts(
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    control: EnvironmentRuntimeControl,
    start_runtime: Callable[[], Awaitable[RunnerProcess]],
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    assert isinstance(control.security, MTLS)
    tls = control.security.tls
    assert tls.ca_file is not None
    assert tls.key_file is not None
    assert tls.cert_file is not None
    credentials = grpc.ssl_channel_credentials(
        root_certificates=await asyncio.to_thread(Path(tls.ca_file).read_bytes),
        private_key=await asyncio.to_thread(Path(tls.key_file).read_bytes),
        certificate_chain=await asyncio.to_thread(Path(tls.cert_file).read_bytes),
    )
    await start_runtime()
    session_id = await create_session(dispatcher, spec, sandbox.execution_identity)
    first_id, second_id = (str(uuid4()) for _ in range(2))
    initial = await dispatcher.submit_input(session_id, first_id, sandbox.name, sandbox.uid, "Reply FIRST")
    first_receipt = (await admitted(dispatcher, initial)).admission
    await model.reply(await model.request(), Text("FIRST"))
    await recorded(history_service, session_id, first_receipt.cursor - 1)

    async with HistoryServiceClient(
        history_service.read_target, request_timeout_s=10, channel_credentials=credentials
    ) as reader:
        prefix = await reader.read_session_events(session_id, limit=1000)
        assert events.of_kind(prefix.entries, "turn_completed")

    original = history_service.process.process
    await history_service.restart()
    assert original.returncode == 0
    assert history_service.process.process is not original

    async with HistoryServiceClient(
        history_service.read_target, request_timeout_s=10, channel_credentials=credentials
    ) as reader:
        retained = await reader.read_session_events(session_id, limit=len(prefix.entries))
        assert retained.entries == prefix.entries
        next_input = await dispatcher.submit_input(session_id, second_id, sandbox.name, sandbox.uid, "Reply SECOND")
        next_receipt = (await admitted(dispatcher, next_input)).admission
        request = await model.request()
        assert request.user_texts == ["Reply FIRST", "Reply SECOND"]
        await model.reply(request, Text("SECOND"))
        await recorded(history_service, session_id, next_receipt.cursor - 1)

        cursor = prefix.entries[-1].cursor
        suffix = await reader.read_session_events(session_id, after_cursor=cursor, limit=1000)
        assert next_receipt.cursor > cursor
        entries = [*prefix.entries, *suffix.entries]
        assert entries == list((await reader.read_session_events(session_id, limit=len(entries))).entries)
        assert [
            row.event.command_admitted.command.command_id for row in events.of_kind(entries, "command_admitted")
        ] == [first_id, second_id]
        assert len(events.of_kind(entries, "turn_completed")) == 2
        assert model.request_count == 2
        events.assert_contiguous(entries)


if __name__ == "__main__":
    pytest_bazel.main()
