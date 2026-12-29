"""How fast the deployment answers a one-word turn, and how fast a browser can open that session.

**The turn.** A session at low reasoning effort, on the model the deployment offers its harness, is
asked to say PING. Session creation starts the harness and completes its handshake before the app
answers, so the turn runs on a started harness. Timed on the test's clock: from the app answering
the input as accepted (the Dispatcher's receipt, `Turn.accepted`) to the turn's
`TurnCompleted` arriving on the session's event stream. The harness reports the same turn on its own
clock in the frame that ends it: Claude's `result` `duration_ms`, Codex's `turn/completed`
`turn.durationMs`. That span holds the model call and the proxies on its path. The ceiling is on the
difference, the runner's and the app's share, since the model's leg alone varies by seconds.

**The open.** The reads the browser's `sessions/history_sync/` client makes before it can show that answer,
through the app's plain proxy to History, each stage timed from sending its request to reading its last frame:

- `listing`: `HistoryService.ListSessionTurns`, from which the browser picks where to start.
- `follow`: `HistoryService.FollowSession` from there, with the browser's kinds and body budgets, until
  `caught_up`. The session holds one turn, so the browser follows it from the Session's start.

The follow's size on the wire is recorded beside its time.
"""

from __future__ import annotations

import json
import time
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from enum import StrEnum
from uuid import UUID

import httpx
import pytest_bazel
from google.protobuf.json_format import ParseDict
from more_itertools import one
from pydantic import BaseModel, Field

from agentplane.app.testing.client import REQUEST_SECONDS, Client
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import data_frames, rpc_stream
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.env.native.claude import wire as claude_wire  # Both harnesses name their frame module `wire`.
from agentplane.env.native.codex import wire as codex_wire
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.system_tests.driver.agent import Agent
from agentplane.system_tests.driver.environment import Environments
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests:app_fixtures
pytest_plugins = ("agentplane.system_tests.app_fixtures",)

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

PING = "Say exactly the word PING and nothing else. Do not use any tool."
# The target for what agentplane adds to the harness's own turn: the runner's journal, the app's
# ingest and stream, and the trip to the test's host. A small fixed cost, whatever the turn's length.
ADDED_SECONDS = 0.5


class Stage(StrEnum):
    LISTING = "listing"
    FOLLOW = "follow"


# Regression gates, not targets: each sits about an order of magnitude above what its stage should
# cost, so a breach names a stage that broke rather than a slow network. A developer host has seen
# the app's first byte in about 0.1 s, so a second is a lookup gone wrong: the listing is one indexed
# read of the Session's turns, and the follow a bounded read of one turn's Events.
CEILINGS = {Stage.LISTING: 1.0, Stage.FOLLOW: 2.0}

# What the browser asks History for, as `opening`, `VIEW_KINDS` and `viewFilter` in
# frontend/sessions/history_sync/{window,view}.ts form it. Keep them in step.
LISTED_TURNS = 20
VIEW_KINDS = [
    history_service_pb2.EVENT_KIND_HARNESS_STARTED,
    history_service_pb2.EVENT_KIND_HARNESS_EXITED,
    history_service_pb2.EVENT_KIND_HARNESS_LOST,
    history_service_pb2.EVENT_KIND_COMMAND_ADMITTED,
    history_service_pb2.EVENT_KIND_COMMAND_FAILED,
    history_service_pb2.EVENT_KIND_COMMAND_NOOP,
    history_service_pb2.EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED,
    history_service_pb2.EVENT_KIND_TURN_STARTED,
    history_service_pb2.EVENT_KIND_TURN_COMPLETED,
    history_service_pb2.EVENT_KIND_ITEM_STARTED,
    history_service_pb2.EVENT_KIND_TEXT_DELTA,
    history_service_pb2.EVENT_KIND_TOOL_ARGUMENTS_DELTA,
    history_service_pb2.EVENT_KIND_TOOL_ARGUMENTS,
    history_service_pb2.EVENT_KIND_TOOL_OUTPUT_DELTA,
    history_service_pb2.EVENT_KIND_ITEM_COMPLETED,
    history_service_pb2.EVENT_KIND_MODEL_CHANGED,
    history_service_pb2.EVENT_KIND_CONVERSATION_RECONCILED,
    history_service_pb2.EVENT_KIND_REASONING_EFFORT_CHANGED,
    history_service_pb2.EVENT_KIND_SETUP_STARTED,
    history_service_pb2.EVENT_KIND_SETUP_OUTPUT,
    history_service_pb2.EVENT_KIND_SETUP_FINISHED,
    history_service_pb2.EVENT_KIND_SETUP_INTERRUPTED,
    history_service_pb2.EVENT_KIND_HARNESS_LAUNCH_FAILED,
]
KIB = 1024
VIEW = history_service_pb2.ViewFilter(
    skip_superseded_deltas=True,
    bodies=[
        history_service_pb2.BodyBudget(
            field=history_service_pb2.BODY_FIELD_TEXT,
            item_kinds=[event_pb2.ITEM_KIND_REASONING],
            max_bytes=512,
            prefix_bytes=512,
        ),
        history_service_pb2.BodyBudget(
            field=history_service_pb2.BODY_FIELD_TEXT, max_bytes=64 * KIB, prefix_bytes=64 * KIB
        ),
        history_service_pb2.BodyBudget(
            field=history_service_pb2.BODY_FIELD_TOOL_ARGUMENTS, max_bytes=2 * KIB, prefix_bytes=2 * KIB
        ),
        history_service_pb2.BodyBudget(field=history_service_pb2.BODY_FIELD_TOOL_OUTPUT, max_bytes=0, prefix_bytes=0),
        history_service_pb2.BodyBudget(
            field=history_service_pb2.BODY_FIELD_INPUT, max_bytes=16 * KIB, prefix_bytes=16 * KIB
        ),
    ],
    window_context=True,
)


class Timings(BaseModel):
    harness: str = Field(description="The Harness enum name.")
    model: str
    session_id: UUID
    turn_seconds: float = Field(description="From the app admitting the PING input to its TurnCompleted arriving.")
    harness_seconds: float = Field(description="The same turn as the harness reports it on its own clock.")
    open: dict[Stage, float] = Field(description="Each stage of opening the session.")
    follow_bytes: int = Field(description="What the follow read off the wire, as the test's HTTP client received it.")


@dataclass(frozen=True)
class SessionOpen:
    seconds: dict[Stage, float]
    follow_bytes: int
    answers: list[str]


@contextmanager
def _timed(seconds: dict[Stage, float], stage: Stage) -> Iterator[None]:
    started = time.monotonic()
    yield
    seconds[stage] = time.monotonic() - started


def _harness_seconds(harness: session_pb2.Harness, native: list[str]) -> float:
    """The turn's duration as the harness reports it in the frame that ends the turn."""
    frames = [json.loads(line) for line in native]
    milliseconds: int | None
    match harness:
        case session_pb2.HARNESS_CLAUDE:
            milliseconds = one(
                frame.duration_ms
                for frame in map(claude_wire.parse_frame, frames)
                if isinstance(frame, claude_wire.ResultFrame)
            )
        case session_pb2.HARNESS_CODEX:
            milliseconds = one(
                frame.params.turn.duration_ms
                for frame in map(codex_wire.parse_frame, frames)
                if isinstance(frame, codex_wire.TurnCompleted)
            )
        case _:
            raise AssertionError(f"no reported turn duration for {harness=}")
    assert milliseconds is not None, "the harness completed the turn without reporting its duration"
    return milliseconds / 1000


def _answers(entries: list[event_log_pb2.EventEntry]) -> list[str]:
    """The assistant texts the followed Events complete: what the browser shows as the answer."""
    assistant = {
        entry.event.item_started.item_id
        for entry in entries
        if entry.event.WhichOneof("observation") == "item_started"
        and entry.event.item_started.kind == event_pb2.ITEM_KIND_ASSISTANT_TEXT
    }
    return [
        entry.event.item_completed.text
        for entry in entries
        if entry.event.WhichOneof("observation") == "item_completed" and entry.event.item_completed.item_id in assistant
    ]


async def _open_session(http: httpx.AsyncClient, session_id: UUID) -> SessionOpen:
    seconds: dict[Stage, float] = {}
    with _timed(seconds, Stage.LISTING):
        response = await rpc(
            http,
            "history",
            "ListSessionTurns",
            history_service_pb2.ListSessionTurnsRequest(session_id=str(session_id), limit=LISTED_TURNS),
        )
        response.raise_for_status()
        listing = ParseDict(response.json(), history_service_pb2.ListSessionTurnsResponse())
    # A listing short of its limit holds the Session's first turn, so the browser follows from the start.
    assert len(listing.turns) < LISTED_TURNS, listing
    entries: list[event_log_pb2.EventEntry] = []
    request = history_service_pb2.FollowSessionRequest(
        session_id=str(session_id), after_cursor=0, kinds=VIEW_KINDS, follow=False, view=VIEW
    )
    with _timed(seconds, Stage.FOLLOW):
        async with rpc_stream(http, "history", "FollowSession", request, binary=True) as stream:
            stream.raise_for_status()
            async for data in data_frames(stream):
                frame = history_service_pb2.FollowSessionResponse.FromString(data)
                match frame.WhichOneof("frame"):
                    case "entries":
                        entries.extend(frame.entries.entries)
                    case "context":
                        entries.extend(frame.context.entries)
            follow_bytes = stream.num_bytes_downloaded
    return SessionOpen(
        seconds=seconds, follow_bytes=follow_bytes, answers=_answers(sorted(entries, key=lambda entry: entry.cursor))
    )


async def test_a_one_word_turn_answers_and_its_session_opens_in_time(
    client: Client,
    dispatcher: SessionDispatcherClient,
    base_url: str,
    token: str,
    environments: Environments,
    harness: session_pb2.Harness,
    model: str,
) -> None:
    view = await environments(f"systest-latency-{harness}")
    agent = await Agent.create(client, dispatcher, environment=view, harness=harness, model=model)
    turn = await agent.run(PING)
    turn_seconds = time.monotonic() - turn.accepted
    assert "PING" in turn.answer, turn.transcript
    harness_seconds = _harness_seconds(harness, turn.native)

    async with httpx.AsyncClient(
        base_url=base_url, headers={"Authorization": f"Bearer {token}"}, timeout=REQUEST_SECONDS
    ) as http:
        opened = await _open_session(http, agent.session_id)

    timings = Timings(
        harness=session_pb2.Harness.Name(harness),
        model=model,
        session_id=agent.session_id,
        turn_seconds=turn_seconds,
        harness_seconds=harness_seconds,
        open=opened.seconds,
        follow_bytes=opened.follow_bytes,
    )
    (undeclared_outputs_dir() / f"session_latency-{timings.harness}.json").write_text(timings.model_dump_json(indent=2))

    # The open read the answer back, so no stage was fast by returning nothing.
    assert any("PING" in answer for answer in opened.answers), opened.answers
    added = turn_seconds - harness_seconds
    breaches = (
        [f"turn {turn_seconds:.3f}s, harness {harness_seconds:.3f}s: added {added:.3f}s, ceiling {ADDED_SECONDS}s"]
        if added >= ADDED_SECONDS
        else []
    )
    breaches += [
        f"{stage} {seconds:.3f}s, ceiling {CEILINGS[stage]}s"
        for stage, seconds in opened.seconds.items()
        if seconds >= CEILINGS[stage]
    ]
    assert not breaches, f"{'; '.join(breaches)}\n{timings.model_dump_json()}"


if __name__ == "__main__":
    pytest_bazel.main()
