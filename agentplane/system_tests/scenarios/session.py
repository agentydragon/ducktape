"""Creating Sessions on an exact Sandbox, driving a Codex-harness turn with the scripted model and reading Session and History state, shared by the scenarios."""

import asyncio
from collections.abc import AsyncGenerator
from contextlib import aclosing

import grpc

from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.grpc.calls import ServiceError
from agentplane.history_service.api.history import history_service_pb2
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.system_tests.driver.central_sampler import MODEL, CentralStack
from agentplane.system_tests.driver.tracing import tracer

# gazelle:include_dep @pypi//protobuf


async def follow_history_entries(
    deployed: CentralStack, session_id: str, *, after_cursor: int = 0
) -> AsyncGenerator[event_log_pb2.EventEntry]:
    """Yield committed History entries, resuming at the last covered cursor after renewal."""
    cursor = after_cursor
    attached = False
    while True:
        reconnect = False
        try:
            async with aclosing(deployed.history.follow_session(session_id, after_cursor=cursor)) as frames:
                async for frame in frames:
                    if frame.HasField("entries"):
                        for entry in frame.entries.entries:
                            yield entry
                        cursor = frame.through_cursor
                    elif frame.HasField("caught_up"):
                        cursor = frame.through_cursor
                    elif frame.HasField("reconnect_required"):
                        reconnect = True
                        break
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
) -> int:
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
                        return entry.cursor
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
