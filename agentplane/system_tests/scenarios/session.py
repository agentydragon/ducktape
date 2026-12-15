"""Creating Sessions on an exact Sandbox, driving a Codex-harness turn with the scripted model and reading Session and History state, shared by the scenarios."""

import asyncio
from collections.abc import AsyncGenerator
from contextlib import aclosing

import grpc

from agentplane.grpc.calls import ServiceError
from agentplane.history_service.api.history import history_service_pb2
from agentplane.native.codex.testing.requests import ResponsesRequest
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.sampler.api import sampler_admin_pb2
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.system_tests.driver.central_sampler import MODEL, CentralStack
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.tracing import tracer
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ModelRequest

# gazelle:include_dep @pypi//protobuf


async def follow_history_entries(
    deployed: CentralStack, session_id: str, *, after_cursor: int = 0, through: int | None = None
) -> AsyncGenerator[event_log_pb2.EventEntry]:
    """Yield committed History entries, resuming at the last covered cursor after renewal."""
    cursor = after_cursor
    attached = False
    while through is None or cursor < through:
        reconnect = False
        try:
            async with aclosing(deployed.history.follow_session(session_id, after_cursor=cursor)) as frames:
                async for frame in frames:
                    if frame.HasField("entries"):
                        for entry in frame.entries.entries:
                            if through is not None and entry.cursor > through:
                                return
                            yield entry
                        cursor = frame.through_cursor
                    elif frame.HasField("caught_up"):
                        cursor = frame.through_cursor
                    elif frame.HasField("reconnect_required"):
                        reconnect = True
                        break
                    if through is not None and cursor >= through:
                        return
                    attached = True
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND or attached:
                raise
            await asyncio.sleep(0.2)
            continue
        if not reconnect:
            return


async def wait_for_setup(deployed: CentralStack, session_id: str) -> None:
    """Wait for setup's retained terminal event before starting the short-timeout provider read."""
    with tracer.start_as_current_span("system_test.sampler.setup", attributes={"session.id": session_id}):
        async with asyncio.timeout(60), aclosing(deployed.history.watch_session_summaries()) as changes:
            async for _ in changes:
                try:
                    retained = await deployed.history.read_session_events(session_id, limit=1000)
                except ServiceError as error:
                    if error.code != grpc.StatusCode.NOT_FOUND:
                        raise
                    # Dispatcher admission can precede this Session's first History export.
                    continue
                for entry in retained.entries:
                    if entry.event.HasField("setup_interrupted"):
                        raise AssertionError(f"sampler setup was interrupted for Session {session_id}")
                    if entry.event.HasField("harness_launch_failed"):
                        raise AssertionError(f"sampler could not start setup for Session {session_id}")
                    if entry.event.HasField("setup_finished"):
                        exit_code = entry.event.setup_finished.exit_code
                        assert exit_code == 0, f"sampler setup for Session {session_id} exited {exit_code}"
                        return
            raise TimeoutError("History watch ended before sampler setup finished")


async def wait_for_execution_progress(
    deployed: CentralStack,
    session_id: str,
    kind: event_pb2.ExecutionProgress.Kind,
    phase: event_pb2.ExecutionProgress.Phase,
) -> None:
    with tracer.start_as_current_span(
        "system_test.sampler.execution",
        attributes={
            "session.id": session_id,
            "execution.kind": event_pb2.ExecutionProgress.Kind.Name(kind),
            "execution.phase": event_pb2.ExecutionProgress.Phase.Name(phase),
        },
    ):
        async with asyncio.timeout(60), aclosing(follow_history_entries(deployed, session_id)) as entries:
            async for entry in entries:
                event = entry.event
                if event.HasField("execution_progress"):
                    progress = event.execution_progress
                    if progress.kind == kind and progress.phase == phase:
                        return
        raise TimeoutError(f"History ended before Session {session_id=} {kind=} reached {phase=}")


async def wait_for_turn_status(
    deployed: CentralStack, session_id: str, turn_id: str, status: event_pb2.TurnStatus, *, timeout_s: float = 60
) -> int:
    """Return the terminal event cursor so History checks can wait for this exact turn."""
    with tracer.start_as_current_span("system_test.sampler.turn"):
        async with asyncio.timeout(timeout_s), aclosing(follow_history_entries(deployed, session_id)) as entries:
            async for entry in entries:
                event = entry.event
                if event.HasField("turn_completed") and event.turn_completed.turn_id == turn_id:
                    assert event.turn_completed.status == status, event.turn_completed
                    return entry.cursor
        raise TimeoutError(f"History stream ended before turn {turn_id} completed")


async def wait_for_folded_turn(
    deployed: CentralStack, session_id: str, command_id: str, *, turn_timeout_s: float = 60
) -> None:
    """Require the user-facing History projection to include a completed sampler turn."""
    cursor = await wait_for_turn_status(
        deployed, session_id, command_id, event_pb2.TURN_STATUS_COMPLETED, timeout_s=turn_timeout_s
    )
    summary = await wait_for_history_fold(deployed, session_id, cursor)
    assert summary.last_turn_status == event_pb2.TURN_STATUS_COMPLETED
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary


async def wait_for_history_fold(
    deployed: CentralStack, session_id: str, cursor: int, *, timeout_s: float = 60
) -> history_service_pb2.SessionSummary:
    """Wait for History to project at least the given sampler cursor."""
    async with asyncio.timeout(timeout_s), aclosing(deployed.history.watch_session_summaries()) as changes:
        async for _ in changes:
            try:
                summary = await deployed.history.get_session_summary(session_id)
            except ServiceError as error:
                if error.code == grpc.StatusCode.NOT_FOUND:
                    continue
                raise
            assert summary.feed_status != history_service_pb2.FEED_STATUS_FAILED, summary
            if summary.folded_through >= cursor:
                return summary
    raise TimeoutError(f"History watch ended before folding {session_id=} through {cursor=}")


async def assert_single_command_settlement(deployed: CentralStack, session_id: str, *command_ids: str) -> None:
    counts = dict.fromkeys(command_ids, 0)
    cursor = 0
    while True:
        page = await deployed.history.read_session_events(session_id, after_cursor=cursor, limit=1000)
        for entry in page.entries:
            event = entry.event
            if event.HasField("harness_user_message_confirmed"):
                for command_id in event.harness_user_message_confirmed.origin_command_ids:
                    if command_id in counts:
                        counts[command_id] += 1
            elif event.HasField("command_failed") and event.command_failed.command_id in counts:
                counts[event.command_failed.command_id] += 1
            elif event.HasField("command_noop") and event.command_noop.command_id in counts:
                counts[event.command_noop.command_id] += 1
        if not page.entries:
            break
        assert page.entries[-1].cursor > cursor, page
        cursor = page.entries[-1].cursor
        if cursor >= page.last_cursor:
            break
    assert counts == dict.fromkeys(command_ids, 1), counts


async def assert_projected_ready_for_input(deployed: CentralStack, session_id: str) -> None:
    entities = await read_thread_entities(deployed, session_id)
    (view,) = [entity.view_state for entity in entities.entities if entity.HasField("view_state")]
    assert view.operational.status == history_service_pb2.THREAD_FEED_STATUS_ACTIVE, view
    assert not view.controls.HasField("active_turn_id"), view


async def create_exact_codex_session(
    deployed: CentralStack, session_id: str, *, cwd: str, setup_script: str
) -> session_dispatcher_pb2.CreateSessionResponse:
    """Create a Session pinned to the expected Sandbox incarnation."""
    spec = session_pb2.SessionSpec(
        placement=session_pb2.SessionPlacement(
            central_sampler_v1=session_pb2.CentralSamplerV1Placement(
                executor_environment=session_pb2.ExactEnvironment(name=deployed.sandbox, uid=deployed.sandbox_uid)
            )
        ),
        cwd=cwd,
        model=MODEL,
    )
    created: session_dispatcher_pb2.CreateSessionResponse = await deployed.dispatcher.CreateSession(
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=session_id, spec=spec, identity=deployed.identity, setup_script=setup_script
        ),
        timeout=15,
    )
    return created


async def submit_exact_input(
    deployed: CentralStack, session_id: str, *, command_id: str, text: str
) -> session_dispatcher_pb2.SubmitInputResponse:
    """Submit one command only to the expected exact Sandbox placement."""
    submitted: session_dispatcher_pb2.SubmitInputResponse = await deployed.dispatcher.SubmitInput(
        session_dispatcher_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text=text), timeout=15
    )
    return submitted


async def start_codex_turn(
    deployed: CentralStack,
    scripted: ScriptedUpstream,
    session_id: str,
    *,
    cwd: str,
    command_id: str,
    text: str,
    check_dispatch_command_id: bool = False,
    request_timeout_s: float | None = 30,
) -> tuple[CodexModel, ModelRequest[ResponsesRequest]]:
    model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
    assert isinstance(model, CodexModel)
    await create_exact_codex_session(deployed, session_id, cwd=cwd, setup_script=":\n")
    submitted = await submit_exact_input(deployed, session_id, command_id=command_id, text=text)
    if check_dispatch_command_id:
        assert submitted.dispatch.command_id == command_id
    await wait_for_setup(deployed, session_id)
    request = await (
        model.request() if request_timeout_s is None else asyncio.wait_for(model.request(), timeout=request_timeout_s)
    )
    return model, request


async def get_sampler_session(deployed: CentralStack, session_id: str) -> sampler_admin_pb2.GetSessionResponse:
    snapshot: sampler_admin_pb2.GetSessionResponse = await deployed.sampler_admin.GetSession(
        sampler_admin_pb2.GetSessionRequest(session_id=session_id), timeout=10
    )
    return snapshot


async def read_thread_entities(
    deployed: CentralStack, session_id: str
) -> history_service_pb2.ReadThreadEntitiesResponse:
    return await deployed.history.read_thread_entities(
        history_service_pb2.ReadThreadEntitiesRequest(
            session_id=session_id, range=history_service_pb2.EntityRange(limit=200)
        )
    )
