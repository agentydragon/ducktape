"""One agent session, driven to the end of a turn.

A scenario asks a real harness to do something and then checks what the system recorded, never what
the agent said about it: the model's prose is not a contract, and a scenario that greps it fails on
a paraphrase. What the agent produced is collected all the same, because it is what makes a failure
readable.

Which harness runs is the caller's, not this module's: the runner protocol is the same for both, so
a scenario parametrised over `Harness` gets Claude and Codex from one body.
"""

from __future__ import annotations

import asyncio
import time
from http import HTTPStatus
from typing import Any
from uuid import UUID, uuid4

import httpx
from google.protobuf.json_format import MessageToDict
from tenacity import AsyncRetrying, retry_if_exception, retry_if_result, stop_after_delay, wait_fixed

from agentplane.app.testing.client import REQUEST_SECONDS, Client
from agentplane.app.testing.history_reads import SessionEventReader
from agentplane.app.testing.models import SessionView
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import event_log_pb2, session_pb2
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.driver.turn import TURN_SECONDS, Turn, TurnCollector
from agentplane.testing.scripted_model import ModelRequest, ScriptedModel

# Under the workspace root Runtime enforces; the executor does not mount the state claim.
WORKING_DIRECTORY = "/state/workspaces/work"
# How long a Running environment may still be short of a connected runner. Generous because the gap is
# a container start, not a fixed cost, and a scenario that waits a few seconds here is cheaper than
# one that fails a whole run.
RUNNER_ANSWERS_SECONDS = 120.0


def _runner_not_answering(error: BaseException) -> bool:
    """Retry only a runner that has yet to answer (503). Fail immediately on a refused request."""
    return isinstance(error, httpx.HTTPStatusError) and error.response.status_code == HTTPStatus.SERVICE_UNAVAILABLE


def environment_runtime_startup_retries() -> AsyncRetrying:
    return AsyncRetrying(
        stop=stop_after_delay(RUNNER_ANSWERS_SECONDS),
        wait=wait_fixed(2),
        retry=retry_if_exception(_runner_not_answering),
        reraise=True,
    )


class Agent:
    """One Thread. `run` returns only a successfully completed turn."""

    def __init__(self, client: Client, dispatcher: SessionDispatcherClient, *, session_id: UUID, cursor: int) -> None:
        self._client = client
        self._dispatcher = dispatcher
        self._session_id = session_id
        self._cursor = cursor

    @property
    def session_id(self) -> UUID:
        return self._session_id

    @classmethod
    async def create(
        cls,
        client: Client,
        dispatcher: SessionDispatcherClient,
        *,
        environment: environment_service_pb2.EnvironmentDescriptor,
        harness: session_pb2.Harness,
        model: str,
        instructions: str = "",
        cwd: str = WORKING_DIRECTORY,
    ) -> Agent:
        """Create a Session, waiting out a runner that is up but not yet connected.

        A Running Environment's runner may not answer yet. Retry that `503` with the same
        Session ID; other HTTP errors fail immediately.

        `instructions` are the session's standing orders, in front of the model on every turn; empty
        is the proto's own default and creates the session the runner would create without the field.
        """
        # Keep the same placement and identity on every retry, even if the descriptor changes.
        name, environment_uid, identity_uid = environment.name, environment.uid, environment.identity_uid
        if not environment_uid:
            raise ValueError("Environment UID must be nonempty")
        with tracer.start_as_current_span(
            "system_test.session.create",
            attributes={"environment.name": name, "harness": session_pb2.Harness.Name(harness)},
        ):
            spec = environment_session_spec(
                environment_uid, harness=harness, model=model, cwd=cwd, instructions=instructions
            )
            # Retry the same desired Session even if an earlier create reached the runner.
            session_id = uuid4()
            async for attempt in environment_runtime_startup_retries():
                with attempt:
                    await client.create_session_and_wait(
                        session_id,
                        dispatcher=dispatcher,
                        environment_uid=environment_uid,
                        identity_uid=identity_uid,
                        overrides=MessageToDict(spec),
                    )
                    session_view = await client.wait_for_session_view(session_id, timeout_s=RUNNER_ANSWERS_SECONDS)
                    return cls(client, dispatcher, session_id=session_view.id, cursor=0)
            raise AssertionError("unreachable: reraise=True either returns an agent or raises")

    async def run(self, prompt: str) -> Turn:
        """Send `prompt` and collect the turn it starts. Nothing else drives this session, so reading
        the cursor before submitting cannot miss an event."""
        after = self._cursor
        command_id = f"input-{uuid4().hex[:8]}"
        await self.submit_input(command_id, prompt)
        return await self._collect(after=after, awaiting_command_id=command_id)

    def reconnect(self, client: Client, dispatcher: SessionDispatcherClient) -> None:
        """Use these channels from now on, as after a roll replaced the Pod the earlier ones reached."""
        self._client = client
        self._dispatcher = dispatcher

    async def submit_input(self, command_id: str, text: str) -> session_dispatcher_pb2.Dispatch:
        """Send one command by Session ID; Dispatcher resolves the placement."""
        return await self._dispatcher.submit_input(str(self._session_id), command_id, text)

    async def next_turn(self, *, awaiting_command_id: str | None = None) -> Turn:
        """Collect the next turn after the last one collected, whatever started it: an inbox notice
        the platform delivered, for one. Pass a command ID when the caller is about to submit that
        command; this keeps a retained terminal snapshot from ending the stream before admission.
        `accepted` is when collecting began."""
        return await self._collect(after=self._cursor, awaiting_command_id=awaiting_command_id)

    async def _collect(self, *, after: int, awaiting_command_id: str | None) -> Turn:
        with tracer.start_as_current_span("system_test.turn.wait", attributes={"session.id": str(self._session_id)}):
            collector = TurnCollector(
                after_cursor=after, awaiting_command_id=awaiting_command_id, accepted=time.monotonic()
            )
            reader = SessionEventReader(self._client, self._session_id, after_cursor=after)
            try:
                async with asyncio.timeout(TURN_SECONDS):
                    while True:
                        await reader.read_page()
                        if (turn := collector.collect(reader.entries)) is not None:
                            return turn
                        collector.cursor = reader.cursor
                        await reader.wait_for_next_page()
            finally:
                self._cursor = collector.cursor


async def scripted_turn_with_admission_and_history(
    client: Client,
    agent: Agent,
    *,
    command_id: str,
    prompt: str,
    model: ScriptedModel[Any],
    history_turns: int = 1,
    shell_command: str | None = None,
    shell_call_id: str | None = None,
    response: str = "Done.",
) -> tuple[Turn, list[event_log_pb2.EventEntry], ModelRequest[Any]]:
    turn, request = await drive_scripted_turn(
        agent,
        command_id=command_id,
        prompt=prompt,
        model=model,
        shell_command=shell_command,
        shell_call_id=shell_call_id,
        response=response,
    )
    entries = await history_through_turn(client, agent.session_id, completed_turns=history_turns)
    assert any(
        entry.event.HasField("command_admitted") and entry.event.command_admitted.command.command_id == command_id
        for entry in entries
    ), f"History did not retain command admission {command_id}"
    # FollowSession exposes committed archive entries before History's asynchronous fold applies
    # them. The Thread summary is authoritative only once it covers this completed turn.
    summary: history_service_pb2.SessionSummary = await AsyncRetrying(
        stop=stop_after_delay(REQUEST_SECONDS),
        wait=wait_fixed(0.05),
        retry=retry_if_result(
            lambda row: row.committed_cursor < entries[-1].cursor or row.folded_through < entries[-1].cursor
        ),
    )(client.session_summary, agent.session_id)
    assert summary.committed_cursor >= entries[-1].cursor
    assert summary.folded_through >= entries[-1].cursor
    view: SessionView = await client.session_view(agent.session_id)
    assert view.last_turn_status == "TURN_STATUS_COMPLETED"
    return turn, entries, request


async def history_through_turn(
    client: Client, session_id: UUID, *, completed_turns: int
) -> list[event_log_pb2.EventEntry]:
    """Read the corrected history prefix ending at the requested turn's terminal event."""
    reader = SessionEventReader(client, session_id)
    observed_turns = 0
    async with asyncio.timeout(TURN_SECONDS):
        while True:
            for entry in await reader.read_page():
                if entry.event.HasField("turn_completed"):
                    observed_turns += 1
                    if observed_turns == completed_turns:
                        return [row for row in reader.entries if row.cursor <= entry.cursor]
            await reader.wait_for_next_page()
