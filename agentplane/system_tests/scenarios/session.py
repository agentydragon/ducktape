"""Creating central Sampler Sessions, driving a Codex-harness turn with the scripted model and reading Session and History state, shared by the scenarios."""

import asyncio
from contextlib import aclosing

from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.client import EVERY_SUMMARY_FIELD
from agentplane.proto import event_pb2, session_pb2
from agentplane.system_tests.driver.central_sampler import CentralStack
from agentplane.system_tests.driver.tracing import tracer

# gazelle:include_dep @pypi//protobuf


async def wait_for_turn_status(
    deployed: CentralStack, session_id: str, turn_id: str, status: event_pb2.TurnStatus, *, timeout_s: float = 60
) -> int:
    """Return the terminal event cursor so History checks can wait for this exact turn."""
    with tracer.start_as_current_span("system_test.sampler.turn"):
        async with asyncio.timeout(timeout_s), aclosing(deployed.history.follow_session_entries(session_id)) as entries:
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
    async with (
        asyncio.timeout(timeout_s),
        aclosing(deployed.history.watch_session_summary(session_id, fields=EVERY_SUMMARY_FIELD)) as summaries,
    ):
        async for summary in summaries:
            if summary is None:
                continue
            assert summary.feed_status != history_service_pb2.FEED_STATUS_FAILED, summary
            if summary.folded_through >= cursor:
                return summary
    raise TimeoutError(f"History watch ended before folding {session_id=} through {cursor=}")


async def create_sampler_session(
    deployed: CentralStack, session_id: str, *, model_id: str
) -> session_dispatcher_pb2.CreateSessionResponse:
    response: object = await deployed.dispatcher.CreateSession(
        session_dispatcher_pb2.CreateSessionRequest(
            session_id=session_id,
            identity_uid=deployed.identity.uid,
            spec=session_pb2.SessionSpec(
                placement=session_pb2.SessionPlacement(central_sampler_v1=session_pb2.CentralSamplerV1Placement()),
                model=model_id,
            ),
        ),
        timeout=15,
    )
    assert isinstance(response, session_dispatcher_pb2.CreateSessionResponse), response
    return response


async def submit_exact_input(
    deployed: CentralStack, session_id: str, *, command_id: str, text: str
) -> session_dispatcher_pb2.SubmitInputResponse:
    """Submit one command to the exact Session ID."""
    submitted: session_dispatcher_pb2.SubmitInputResponse = await deployed.dispatcher.SubmitInput(
        session_dispatcher_pb2.SubmitInputRequest(session_id=session_id, command_id=command_id, text=text), timeout=15
    )
    return submitted
