"""Drive a Runner through its configured control listener and read Events from History ingress."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncGenerator, AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from typing import Self
from uuid import NAMESPACE_URL, UUID, uuid5

import grpc
import pytest

from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.gateway import Gateway
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.env.e2e.testing.process import RunningRunner, history_snapshot
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.client import HistoryServiceClient
from agentplane.history_service.testing.go_service import GoHistoryService, wait_for_history_session
from agentplane.history_service.testing.unstored_ranges import unstored_ranges
from agentplane.proto import environment_runtime_state_pb2, event_log_pb2, session_pb2

# The `Runner` stub types its calls; mypy reads stubs only from direct deps.
# gazelle:include_dep //agentplane/env/runtime/control:environment_runtime_pb2_grpc
# gazelle:include_dep @pypi//protobuf


class StreamClosedError(Exception):
    """The session has nothing more to run, and every Event it journaled is read."""


class SessionSealedError(StreamClosedError):
    """The session's journal is sealed, and read to its seal at `cursor`."""

    def __init__(self, cursor: int) -> None:
        super().__init__(f"{cursor=}")
        self.cursor = cursor


def runner_test_session_id(label: str) -> str:
    """Map a readable test label to a stable UUID accepted by real History ingress."""
    try:
        UUID(label)
    except ValueError:
        return str(uuid5(NAMESPACE_URL, f"https://ducktape.test/runner-session/{label}"))
    return label


async def refusal(operation: Awaitable[object]) -> grpc.StatusCode:
    """The status the runner refused the call `operation` makes with."""
    with pytest.raises(grpc.aio.AioRpcError) as refused:
        await operation
    return refused.value.code()


class SessionFollow:
    """One session's Events after a cursor, from the snapshot `attached` on. Reading ends once the
    session has nothing more to run: its harness exited or its setup or launch failed. A command
    submitted through this follow may wake a dormant session and continue the same event stream."""

    def __init__(
        self, gateway: Gateway, history: HistoryServiceClient, attached: session_pb2.Attached, after_cursor: int
    ) -> None:
        self._gateway = gateway
        self._history = history
        self.attached = attached
        self._guard = harness_host_pb2.DeliveryGuard(
            environment_uid=attached.spec.placement.environment_hosted.environment.uid, placement_generation=1
        )
        self.seen: list[event_log_pb2.EventEntry] = []
        self._cursor = after_cursor
        self._pending: list[event_log_pb2.EventEntry] = []
        self._watch: AsyncGenerator[history_service_pb2.FollowSessionResponse] | None = None
        self._ended = (
            attached.harness_state == session_pb2.HARNESS_STATE_STOPPED
            and attached.setup_state != session_pb2.SETUP_STATE_RUNNING
            and attached.launch_outcome != session_pb2.LAUNCH_OUTCOME_PENDING
        )

    @property
    def cursor(self) -> int:
        """The last source-local cursor read; a later follow continues after it."""
        return self._cursor

    async def submit_input(self, command_id: str, text: str) -> None:
        """Submit text and return once the runner admitted it."""
        host = await self._gateway.control.host()
        await host.SubmitInput(
            harness_host_pb2.SubmitInputRequest(
                guard=self._guard, session_id=self.attached.session_id, command_id=command_id, text=text
            )
        )
        self._ended = False

    async def interrupt_turn(self, command_id: str, turn_id: str) -> None:
        host = await self._gateway.control.host()
        await host.InterruptTurn(
            harness_host_pb2.InterruptTurnRequest(
                guard=self._guard, session_id=self.attached.session_id, command_id=command_id, turn_id=turn_id
            )
        )

    async def change_model(self, command_id: str, model: str) -> None:
        host = await self._gateway.control.host()
        await host.ChangeModel(
            harness_host_pb2.ChangeModelRequest(
                guard=self._guard, session_id=self.attached.session_id, command_id=command_id, model=model
            )
        )

    async def change_reasoning_effort(self, command_id: str, effort: str) -> None:
        host = await self._gateway.control.host()
        await host.ChangeReasoningEffort(
            harness_host_pb2.ChangeReasoningEffortRequest(
                guard=self._guard, session_id=self.attached.session_id, command_id=command_id, effort=effort
            )
        )

    async def next_entry(self) -> event_log_pb2.EventEntry:
        session_id = self.attached.session_id
        while not self._pending:
            try:
                page = await self._history.read_session_events(session_id, after_cursor=self._cursor, limit=1000)
            except ServiceError as error:
                if error.code != grpc.StatusCode.NOT_FOUND:
                    raise
                # CreateSession can be acknowledged before its first ingress push binds the History row.
                await wait_for_history_session(self._history, session_id)
                continue
            self._pending.extend(page.entries)
            if self._pending:
                break
            # Settlements and operator removals cover cursors without an Event. Move the source
            # cursor across only a contiguous reported range; never infer coverage from a short page.
            for first, last in unstored_ranges(page):
                if first <= self._cursor + 1 and last > self._cursor:
                    self._cursor = last
            if page.HasField("feed_state") and page.feed_state.HasField("sealed"):
                seal_cursor = page.feed_state.sealed.cursor
                if self._cursor < seal_cursor:
                    raise RuntimeError(
                        f"History sealed {session_id} at {seal_cursor} with an uncovered cursor after {self._cursor}"
                    )
                raise SessionSealedError(seal_cursor)
            # Process exit can precede activation's command settlement. Read through the
            # runner's current published cursor once that work finishes, even if ingress lags.
            if self._ended and self._cursor >= self.attached.last_cursor:
                sessions = await self._gateway.control.list_sessions()
                session = next((row for row in sessions if row.session_id == session_id), None)
                if session is not None and (session.active_turn_id or session.pending_commands):
                    # The host status replaces Runtime's per-Session busy diagnostic.
                    await asyncio.sleep(0.01)
                    continue
                snapshot = await history_snapshot(self._history, session_id)
                if (
                    session is not None
                    and session.WhichOneof("host") == "environment_hosted"
                    and session.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
                    and self._cursor >= snapshot.last_cursor
                ):
                    raise StreamClosedError
            await self._wait_for_history_change()
        entry = self._pending.pop(0)
        event = entry.event
        self._cursor = entry.cursor
        self.seen.append(entry)
        if entry.cursor > self.attached.last_cursor and event.HasField("harness_started"):
            self._ended = False
        if entry.cursor > self.attached.last_cursor and event.HasField("harness_exited"):
            self._ended = True
        if event.HasField("setup_finished"):
            self._ended = event.setup_finished.exit_code != 0
        if event.HasField("setup_interrupted") or event.HasField("harness_launch_failed"):
            self._ended = True
        return entry

    async def _wait_for_history_change(self) -> None:
        while True:
            if self._watch is None:
                self._watch = self._history.follow_session(
                    session_id=self.attached.session_id, after_cursor=self._cursor
                )
            try:
                response = await anext(self._watch)
            except StopAsyncIteration:
                await self._watch.aclose()
                self._watch = None
                continue
            except ServiceError as error:
                await self._watch.aclose()
                self._watch = None
                if error.code != grpc.StatusCode.NOT_FOUND:
                    raise
                await wait_for_history_session(self._history, self.attached.session_id)
                return
            if response.HasField("reconnect_required"):
                await self._watch.aclose()
                self._watch = None
                continue
            # FollowSession's opening snapshot closes the read/subscribe race. If it only reports
            # the cursor we already read, retain the stream and wait for a raw ingress change.
            if response.HasField("caught_up") and response.through_cursor <= self._cursor:
                continue
            return

    async def close(self) -> None:
        """Cancel the follower's long-lived History watch."""
        if self._watch is not None:
            await self._watch.aclose()
            self._watch = None

    async def until(
        self, accept: Callable[[event_log_pb2.EventEntry], bool], *, timeout_s: float = 60
    ) -> event_log_pb2.EventEntry:
        """Read entries until one satisfies `accept`, and return it."""
        async with asyncio.timeout(timeout_s):
            while not accept(entry := await self.next_entry()):
                pass
            return entry

    async def drain_until_end(self) -> None:
        try:
            while True:
                await self.next_entry()
        except StreamClosedError:
            return


class RunnerDriver:
    def __init__(self, gateway: Gateway, history: HistoryServiceClient) -> None:
        self.gateway = gateway
        self.history = history
        self._followers: list[SessionFollow] = []

    async def attach(
        self,
        session_id: str,
        *,
        spec: session_pb2.SessionSpec | None = None,
        setup_script: str | None = None,
        after_cursor: int = 0,
    ) -> SessionFollow:
        """Follow after `after_cursor`, durably reserving or confirming the session when given a spec."""
        session_id = runner_test_session_id(session_id)
        if spec is None:
            session = next((found for found in await self.list_sessions() if found.session_id == session_id), None)
            if session is None:
                raise grpc.aio.AioRpcError(
                    grpc.StatusCode.NOT_FOUND, grpc.aio.Metadata(), grpc.aio.Metadata(), f"no session {session_id}"
                )
            attached = await history_snapshot(self.history, session_id)
            hosted = session.environment_hosted
            attached.setup_state = hosted.setup
            attached.harness_state = (
                session_pb2.HARNESS_STATE_RUNNING
                if hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
                else session_pb2.HARNESS_STATE_STOPPED
            )
            attached.active_turn_id = session.active_turn_id
            return self._follow(attached, after_cursor)
        host = await self.gateway.control.host()
        create = harness_host_pb2.CreateSessionRequest(
            guard=harness_host_pb2.DeliveryGuard(
                environment_uid=spec.placement.environment_hosted.environment.uid, placement_generation=1
            ),
            session_id=session_id,
            spec=spec,
            execution_identity=self.gateway.execution_identity,
        )
        if setup_script is not None:
            create.setup_script = setup_script
        attached = (await host.CreateSession(create)).attached
        return self._follow(attached, after_cursor)

    def _follow(self, attached: session_pb2.Attached, after_cursor: int) -> SessionFollow:
        follow = SessionFollow(self.gateway, self.history, attached, after_cursor)
        self._followers.append(follow)
        return follow

    async def codex_process(self) -> session_pb2.HarnessProcessStatus:
        """Read the Runtime status and require exactly one process, the shared Codex app server."""
        runner = await self.gateway.control.runner()
        status: session_pb2.EnvironmentRuntimeStatus = await runner.GetStatus(session_pb2.GetStatusRequest())
        (process,) = status.processes
        assert process.harness == session_pb2.HARNESS_CODEX
        return process

    async def list_sessions(self) -> list[harness_host_pb2.Session]:
        return await self.gateway.control.list_sessions()

    async def quiesce(self) -> session_pb2.QuiesceResponse:
        """Request quiesce, then verify History committed every acknowledged Session seal."""
        runner = await self.gateway.control.runner()
        response = await runner.Quiesce(session_pb2.QuiesceRequest())
        await self.gateway.control.wait_for_facts(
            environment_runtime_state_pb2.EnvironmentRuntimeFacts(quiesce_stage=session_pb2.QUIESCE_STAGE_QUIESCED)
        )
        sessions = await self.gateway.control.list_sessions()
        for session in sessions:
            page = await self.history.read_session_events(session.session_id, after_cursor=0, limit=1)
            if not page.HasField("feed_state") or not page.feed_state.HasField("sealed"):
                raise RuntimeError(f"Runner acknowledged quiesce without a History seal for {session.session_id}")
            if page.feed_state.sealed.cursor != page.last_cursor:
                raise RuntimeError(
                    f"History sealed {session.session_id} at {page.feed_state.sealed.cursor}, "
                    f"but its committed watermark is {page.last_cursor}"
                )
        return response

    async def close(self) -> None:
        """Close all follower watches created by this driver."""
        await asyncio.gather(*(follower.close() for follower in self._followers))
        self._followers.clear()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(self, *_exc: object) -> None:
        await self.close()


@asynccontextmanager
async def running(
    config: RunnerTestConfig, gateway: Gateway, history_service: GoHistoryService
) -> AsyncIterator[RunningRunner]:
    """Start the Go executable against a scriptable control peer and real History ingress."""
    async with (
        history_ingress(history_service.ingress_target) as ingress,
        RunningRunner(config, gateway, history=history_service.reader, ingress_endpoint=ingress) as runner,
    ):
        yield runner
