"""The real Go app's Runner Gateway path under faults a deployment cannot be made to produce: a
harness killed or a runner restarted mid-turn, an app replica exiting, and History's archive held
back. Also exercises independent History readers and turns archived without a reader."""

from __future__ import annotations

import asyncio
import itertools
import logging
import shlex
from collections.abc import AsyncIterator, Callable
from pathlib import Path
from typing import Any
from uuid import UUID, uuid4

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, ParseDict
from sqlalchemy import select
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.app.testing.client import Client
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.history_reads import SessionEventReader
from agentplane.app.testing.replication_process import AppProcess, GatewayAccess, SandboxesAccess, app_process
from agentplane.env.e2e.testing.claude_transcript import wait_for_claude_transcript
from agentplane.env.e2e.testing.failure_journal import FailureEvidence
from agentplane.env.e2e.testing.process import RunningRunner, kill_harness
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.fold.models import ThreadCheckpoint, ThreadEntity, ThreadPayloadChunk
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.history_service.testing.protojson import thread_entity_from_record
from agentplane.proto import command_pb2, event_log_pb2, event_pb2, session_pb2
from agentplane.sandboxes.testing.kubernetes import SANDBOX, SandboxCluster
from agentplane.session_dispatcher.client import SandboxControlClient, SandboxRunner
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, accepted_session, admitted
from agentplane.testing.scripted_model import ScriptedModel, ShellCall, Text

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# pytest loads this plugin by name from the test target's args.
# gazelle:include_dep //agentplane/app/testing:pytest_logfile

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
# gazelle:include_dep //agentplane/app/testing:runtime_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures", "agentplane.app.testing.runtime_fixtures")

SESSIONS = f"/sandboxes/{SANDBOX}/sessions"


@pytest.fixture
async def failed_bridge_state(
    request: pytest.FixtureRequest, runner: RunningRunner, event_logs: SessionHistory, sandbox_runner: SandboxRunner
) -> AsyncIterator[None]:
    """Preserve each service's cursor and admission state when an app-level bridge case fails.

    The `runner` fixture retains the harness-owned history and runner state on failure.
    """
    yield
    if (evidence := FailureEvidence.for_failed_call(request)) is None:
        return
    state: dict[str, Any] = {}
    for session in await sandbox_runner.list_sessions():
        session_id = session.session_id
        observed: dict[str, Any] = {"runner_cursor": runner.journal_cursor(session_id)}
        state[session_id] = observed
        try:
            async with asyncio.timeout(5):
                thread_id = UUID(session_id)
                observed["history_cursor"] = await event_logs.last_cursor(thread_id)
                observed["history_watermark"] = await event_logs.read_watermark(thread_id)
                scope = await event_logs.session_summary(thread_id)
                observed["history_scope"] = (
                    None
                    if scope is None or not scope.HasField("projection_epoch")
                    else {"projection_epoch": scope.projection_epoch, "through_cursor": scope.folded_through}
                )
                page = await event_logs.reader.read_session_events(session_id, after_cursor=0, limit=1)
                observed["history_cursor"] = page.last_cursor
                observed["history_feed"] = MessageToDict(page.feed_state) if page.HasField("feed_state") else None
        except Exception as error:
            observed["history_error"] = repr(error)
            logging.getLogger(__name__).warning("bridge failure history state capture failed", exc_info=True)
    evidence.write_json("bridge-state.json", state)


async def _create(
    http: httpx.AsyncClient, spec: session_pb2.SessionSpec, session_id: UUID, sandbox_uid: str, identity_name: str
) -> str:
    """Create a Session through the app, then wait for History to project its Thread."""
    exact_spec = session_pb2.SessionSpec()
    exact_spec.CopyFrom(spec)
    if exact_spec.placement.WhichOneof("kind") != "environment_hosted":
        raise ValueError("App bridge recovery tests require an environment-hosted Session")
    exact_spec.placement.environment_hosted.environment.name = SANDBOX
    exact_spec.placement.environment_hosted.environment.uid = sandbox_uid
    opened = await http.post(
        SESSIONS,
        json={
            "session_id": str(session_id),
            "sandbox_uid": sandbox_uid,
            "identity_name": identity_name,
            "spec": MessageToDict(exact_spec),
        },
    )
    assert opened.status_code == 201, opened.text
    thread_id = str(opened.json()["sessionId"])
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            metadata = await http.get(f"/upstream/app/v1/threads/{thread_id}")
            summary = await http.get(f"/upstream/history/v1/sessions/{thread_id}/summary")
            assert metadata.status_code == 200, metadata.text
            assert summary.status_code == 200, summary.text
    return thread_id


async def _runner_session(runner: SandboxRunner, thread_id: str | UUID) -> harness_host_pb2.Session:
    sessions = await runner.list_sessions()
    return next(session for session in sessions if session.session_id == str(thread_id))


async def _kill_harness(runner: RunningRunner, sandbox_runner: SandboxRunner, thread_id: str | UUID) -> None:
    await kill_harness(runner, await sandbox_runner.status(), str(thread_id))


@pytest.fixture
def sandbox_runner(
    sandbox: SandboxCluster, sandbox_control: SandboxControlClient, runner: RunningRunner
) -> SandboxRunner:
    """The production Runner Gateway's proxy for this test's Sandbox."""
    return sandbox_control.runner(sandbox.destination)


async def _stored_events(
    http: httpx.AsyncClient,
    thread_id: str,
    *,
    until: str,
    matches: Callable[[list[event_log_pb2.EventEntry]], bool] | None = None,
) -> list[event_log_pb2.EventEntry]:
    """Read the corrected durable prefix through the first matching typed History observation."""
    reader = SessionEventReader(Client(http), UUID(thread_id))
    async with asyncio.timeout(30):
        while True:
            entries = list(reader.entries)
            for index, entry in enumerate(entries):
                if entry.event.WhichOneof("observation") != until:
                    continue
                prefix = entries[: index + 1]
                if matches is None or matches(prefix):
                    return prefix
            await reader.read_page()
            await reader.wait_for_next_page()


def _turn_completed_for_command(
    entries: list[event_log_pb2.EventEntry], command_id: str, *, status: int | None = None
) -> bool:
    admissions = [
        entry
        for entry in entries
        if entry.event.WhichOneof("observation") == "command_admitted"
        and entry.event.command_admitted.command.command_id == command_id
    ]
    if not admissions:
        return False
    admission_cursor = admissions[0].cursor
    turn_ids = {
        entry.event.harness_user_message_confirmed.turn_id
        for entry in entries
        if entry.cursor > admission_cursor
        and entry.event.WhichOneof("observation") == "harness_user_message_confirmed"
        and command_id in entry.event.harness_user_message_confirmed.origin_command_ids
    }
    return any(
        entry.cursor > admission_cursor
        and entry.event.WhichOneof("observation") == "turn_completed"
        and entry.event.turn_completed.turn_id in turn_ids
        and (status is None or entry.event.turn_completed.status == status)
        for entry in entries
    )


async def _folded_items(
    history: History, thread_id: str
) -> tuple[dict[str, history_service_pb2.ThreadEntity], list[ThreadPayloadChunk]]:
    """The current item rows and payload chunks from the History Service's thread fold."""
    async with history.sessions() as session:
        checkpoint = await session.get(ThreadCheckpoint, UUID(thread_id))
        if checkpoint is None:
            return {}, []
        rows = await session.scalars(
            select(ThreadEntity).where(
                ThreadEntity.thread_id == UUID(thread_id),
                ThreadEntity.projection_epoch == checkpoint.projection_epoch,
                ThreadEntity.entity_kind == "item",
            )
        )
        chunks = await session.scalars(
            select(ThreadPayloadChunk).where(
                ThreadPayloadChunk.thread_id == UUID(thread_id),
                ThreadPayloadChunk.projection_epoch == checkpoint.projection_epoch,
            )
        )
        return {row.entity_id: thread_entity_from_record(row) for row in rows}, list(chunks)


def _folded_body(chunks: list[ThreadPayloadChunk], reference: history_service_pb2.ThreadPayloadReference) -> str:
    field = history_service_pb2.ThreadPayloadField.Name(reference.field).removeprefix("THREAD_PAYLOAD_FIELD_").lower()
    indexed = {
        chunk.chunk_index: chunk.text
        for chunk in chunks
        if chunk.projection_epoch == reference.projection_epoch
        and chunk.owner_cursor == reference.owner_cursor
        and chunk.owner_id == reference.owner_id
        and chunk.field == field
        and chunk.generation == reference.generation
    }
    return "".join(indexed[index] for index in range(reference.chunk_count) if index in indexed)


async def _wait_for_folded_items(
    history: History,
    thread_id: str,
    matches: Callable[[dict[str, history_service_pb2.ThreadEntity], list[ThreadPayloadChunk]], bool],
) -> tuple[dict[str, history_service_pb2.ThreadEntity], list[ThreadPayloadChunk]]:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            items, chunks = await _folded_items(history, thread_id)
            details = {
                item_id: {
                    "state": MessageToDict(item.item),
                    "text": _folded_body(chunks, item.item.text_ref),
                    "arguments": _folded_body(chunks, item.item.arguments_ref),
                    "output": _folded_body(chunks, item.item.output_ref),
                }
                for item_id, item in items.items()
            }
            assert matches(items, chunks), f"folded items did not reach the expected state: {details=}"
            return items, chunks
    raise AssertionError("unreachable")


async def _next_model_request(model: ScriptedModel) -> Any:
    async with asyncio.timeout(30):
        return await model.request()


async def _submit_input(
    http: httpx.AsyncClient, thread_id: str | UUID, sandbox_uid: str, *, command_id: str, text: str
) -> httpx.Response:
    response = await http.post(
        f"/upstream/dispatcher/v1/sessions/{thread_id}:submitInput",
        json={"sandbox": SANDBOX, "sandboxUid": sandbox_uid, "commandId": command_id, "text": text},
    )
    assert response.status_code == 200, response.text
    return response


async def _open_thread_with_seed(
    http: httpx.AsyncClient,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    sandbox_uid: str,
    identity_name: str,
    *,
    seed_prompt: str,
    seed_answer: str,
) -> str:
    thread_id = await _create(http, spec, uuid4(), sandbox_uid, identity_name)
    await _submit_input(http, thread_id, sandbox_uid, command_id="seed-input", text=seed_prompt)
    request = await _next_model_request(model)
    assert request.user_texts[-1] == seed_prompt
    await model.reply(request, Text(seed_answer))
    await _stored_events(
        http,
        thread_id,
        until="turn_completed",
        matches=lambda entries: _turn_completed_for_command(
            entries, "seed-input", status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    return thread_id


@pytest.mark.parametrize("stop_mode", ["interrupt", "shutdown", "kill"])
async def test_stream_recovery_reports_the_content_the_model_receives(
    http: httpx.AsyncClient,
    sandbox: SandboxCluster,
    sandbox_runner: SandboxRunner,
    model: ScriptedModel,
    runner: RunningRunner,
    history: History,
    spec: session_pb2.SessionSpec,
    failed_bridge_state: None,
    stop_mode: str,
) -> None:
    seed_prompt, seed_answer = "Remember the seed prompt", "SEED_ANSWER_FOR_STREAM_RECOVERY"
    partial = "PARTIAL_STREAM_MUST_STAY_UNFINISHED"
    sandbox_uid = sandbox_runner.destination.target.uid
    thread_id = await _open_thread_with_seed(
        http,
        model,
        spec,
        sandbox_uid,
        sandbox.execution_identity_name,
        seed_prompt=seed_prompt,
        seed_answer=seed_answer,
    )
    await _submit_input(http, thread_id, sandbox_uid, command_id="streaming-input", text="Start a long answer")
    request = await _next_model_request(model)
    await model.hold_after_first_delta(request, Text(partial))
    items, chunks = await _wait_for_folded_items(
        history,
        thread_id,
        lambda rows, payloads: any(_folded_body(payloads, row.item.text_ref) == partial for row in rows.values()),
    )
    item_id = next(row.entity_id for row in items.values() if _folded_body(chunks, row.item.text_ref) == partial)
    assert items[item_id].item.WhichOneof("completion") is None
    turn_id, before = await _interrupt_and_recover(http, runner, sandbox_runner, thread_id, stop_mode)
    await _submit_input(
        http, thread_id, sandbox_uid, command_id="stream-recovery-input", text="Continue after recovery"
    )
    request = await _next_model_request(model)
    recovery_cursor = await _wait_for_conversation_reconciliation(http, runner, thread_id, turn_id, before)
    items, chunks = await _wait_for_folded_items(
        history,
        thread_id,
        lambda rows, payloads: (
            rows[item_id].revision_cursor >= recovery_cursor
            and rows[item_id].item.recovery
            in {event_pb2.RECOVERY_DISPOSITION_RETAINED, event_pb2.RECOVERY_DISPOSITION_ABSENT}
        ),
    )
    assert _folded_body(chunks, items[item_id].item.text_ref) == partial
    disposition = items[item_id].item.recovery
    assert seed_prompt in request.user_texts
    assert seed_answer in request.assistant_texts
    assert (partial in request.assistant_texts) == (disposition == event_pb2.RECOVERY_DISPOSITION_RETAINED)
    await model.reply(request, Text("STREAM_RECOVERY_DONE"))
    await _stored_events(
        http,
        thread_id,
        until="turn_completed",
        matches=lambda entries: (
            any(
                entry.event.WhichOneof("observation") == "item_completed"
                and entry.event.item_completed.WhichOneof("outcome") == "text"
                and entry.event.item_completed.text == "STREAM_RECOVERY_DONE"
                for entry in entries
            )
            and _turn_completed_for_command(entries, "stream-recovery-input", status=event_pb2.TURN_STATUS_COMPLETED)
        ),
    )


async def _interrupt_and_recover(
    http: httpx.AsyncClient, runner: RunningRunner, sandbox_runner: SandboxRunner, thread_id: str, mode: str
) -> tuple[str, int]:
    session = await _runner_session(sandbox_runner, thread_id)
    turn_id = session.active_turn_id
    assert turn_id
    existing = await runner.history_entries(thread_id)
    before = existing[-1].cursor if existing else 0
    if mode == "kill":
        await _kill_harness(runner, sandbox_runner, thread_id)
    elif mode == "interrupt":
        response = await http.post(
            f"/upstream/dispatcher/v1/sessions/{thread_id}:interruptTurn",
            json={
                "expectedSandboxUid": sandbox_runner.destination.target.uid,
                "commandId": "interrupt-for-recovery",
                "turnId": turn_id,
            },
        )
        assert response.status_code == 200, response.text
        assert response.json()["dispatch"]["state"] == "DELIVERY_STATE_QUEUED_IN_DISPATCHER"
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                receipt = await http.get("/upstream/dispatcher/v1/dispatches/interrupt-for-recovery")
                assert receipt.status_code == 200, receipt.text
                dispatch = receipt.json()["dispatch"]
                assert dispatch["commandId"] == "interrupt-for-recovery"
                assert dispatch["sessionId"] == thread_id
                assert dispatch["state"] == "DELIVERY_STATE_RUNNER_ADMITTED", dispatch
    else:
        await runner.restart()
    expected = event_pb2.TURN_STATUS_PROCESS_LOST if mode == "kill" else event_pb2.TURN_STATUS_INTERRUPTED
    await _stored_events(
        http,
        thread_id,
        until="turn_completed",
        matches=lambda entries: any(
            entry.event.WhichOneof("observation") == "turn_completed"
            and entry.event.turn_completed.turn_id == turn_id
            and entry.event.turn_completed.status == expected
            for entry in entries
        ),
    )
    if mode != "interrupt":
        await _stored_events(http, thread_id, until="harness_exited")

    return turn_id, before


async def _wait_for_conversation_reconciliation(
    http: httpx.AsyncClient, runner: RunningRunner, thread_id: str, turn_id: str, before: int
) -> int:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            reports = [
                entry
                for entry in await runner.history_entries(thread_id, after=before)
                if entry.event.HasField("conversation_reconciled")
                and entry.event.conversation_reconciled.turn_id == turn_id
            ]
            assert reports
    expected_report = reports[-1].cursor
    entries = await _stored_events(
        http,
        thread_id,
        until="conversation_reconciled",
        matches=lambda entries: any(
            entry.origin.sequence == expected_report
            and entry.event.WhichOneof("observation") == "conversation_reconciled"
            and entry.event.conversation_reconciled.turn_id == turn_id
            for entry in entries
        ),
    )
    return next(
        entry.cursor
        for entry in entries
        if entry.origin.sequence == expected_report
        and entry.event.WhichOneof("observation") == "conversation_reconciled"
        and entry.event.conversation_reconciled.turn_id == turn_id
    )


@pytest.mark.parametrize("stop_mode", ["interrupt", "shutdown", "kill"])
async def test_tool_recovery_reports_context_without_repeating_side_effects(
    http: httpx.AsyncClient,
    sandbox: SandboxCluster,
    sandbox_runner: SandboxRunner,
    model: ScriptedModel,
    runner: RunningRunner,
    history: History,
    spec: session_pb2.SessionSpec,
    workspace: Path,
    failed_bridge_state: None,
    stop_mode: str,
) -> None:
    seed_prompt, seed_answer = "Remember the tool test seed", "SEED_ANSWER_FOR_TOOL_RECOVERY"
    recovery_prompt = "After resume, answer without rerunning the old tool"
    marker = workspace / "tool-side-effects"
    ready = workspace / "tool-started"
    token = "UNKNOWN_TOOL_SIDE_EFFECT"
    command = (
        f"printf '%s\\n' {shlex.quote(token)} >> {shlex.quote(str(marker))}; "
        f"printf '%s\\n' ready > {shlex.quote(str(ready))}; "
        "printf 'partial tool output'; exec sleep 3600"
    )
    codex = spec.placement.environment_hosted.harness == session_pb2.HARNESS_CODEX
    expected = (
        {event_pb2.RECOVERY_DISPOSITION_UNKNOWN}
        if codex
        else {
            event_pb2.RECOVERY_DISPOSITION_RETAINED,
            event_pb2.RECOVERY_DISPOSITION_ABSENT,
            event_pb2.RECOVERY_DISPOSITION_REVISED,
        }
    )
    sandbox_uid = sandbox_runner.destination.target.uid
    thread_id = await _open_thread_with_seed(
        http,
        model,
        spec,
        sandbox_uid,
        sandbox.execution_identity_name,
        seed_prompt=seed_prompt,
        seed_answer=seed_answer,
    )
    await _submit_input(http, thread_id, sandbox_uid, command_id="tool-input", text="Run the blocking side effect once")
    request = await _next_model_request(model)
    await model.reply(request, ShellCall("inflight-tool", command))
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            assert ready.exists(), "the shell tool did not reach its controlled blocking point"
    assert marker.read_text().splitlines() == [token]
    items, chunks = await _wait_for_folded_items(
        history,
        thread_id,
        lambda rows, payloads: any(
            row.item.WhichOneof("completion") is None and token in _folded_body(payloads, row.item.arguments_ref)
            for row in rows.values()
        ),
    )
    incomplete_tools = [
        row
        for row in items.values()
        if row.item.WhichOneof("completion") is None and token in _folded_body(chunks, row.item.arguments_ref)
    ]
    assert len(incomplete_tools) == 1
    assert _folded_body(chunks, incomplete_tools[0].item.output_ref) == ""

    item_id = incomplete_tools[0].entity_id
    turn_id, before = await _interrupt_and_recover(http, runner, sandbox_runner, thread_id, stop_mode)
    await _submit_input(http, thread_id, sandbox_uid, command_id="tool-recovery-input", text=recovery_prompt)
    request = await _next_model_request(model)
    recovery_cursor = await _wait_for_conversation_reconciliation(http, runner, thread_id, turn_id, before)
    items, chunks = await _wait_for_folded_items(
        history,
        thread_id,
        lambda rows, payloads: (
            rows[item_id].revision_cursor >= recovery_cursor and rows[item_id].item.recovery in expected
        ),
    )
    recovered = items[item_id]
    assert not (recovered.item.WhichOneof("completion") == "tool" and recovered.item.tool.succeeded)
    if stop_mode == "kill":
        assert recovered.item.WhichOneof("completion") is None
    assert marker.read_text().splitlines() == [token]
    assert seed_prompt in request.user_texts
    assert seed_answer in request.assistant_texts
    assert ("inflight-tool" in request.tool_calls) == (recovered.item.recovery != event_pb2.RECOVERY_DISPOSITION_ABSENT)
    recovered_output = _folded_body(chunks, recovered.item.output_ref)
    # Codex's display history cannot establish the synthetic model output of an
    # interrupted command. Preserve the observed output without presenting it as retained.
    if not codex and recovered_output and recovered.item.recovery != event_pb2.RECOVERY_DISPOSITION_ABSENT:
        assert any(output.contains(recovered_output) for output in request.tool_outputs)
    assert marker.read_text().splitlines() == [token]
    await model.reply(request, Text("TOOL_RECOVERY_DONE"))
    await _stored_events(
        http,
        thread_id,
        until="turn_completed",
        matches=lambda entries: _turn_completed_for_command(
            entries, "tool-recovery-input", status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    assert marker.read_text().splitlines() == [token]


@pytest.mark.parametrize("stop_mode", ["interrupt", "shutdown", "kill"])
async def test_resume_after_tool_completion_preserves_the_result_and_does_not_repeat_it(
    http: httpx.AsyncClient,
    sandbox: SandboxCluster,
    sandbox_runner: SandboxRunner,
    model: ScriptedModel,
    runner: RunningRunner,
    history: History,
    spec: session_pb2.SessionSpec,
    workspace: Path,
    failed_bridge_state: None,
    stop_mode: str,
) -> None:
    seed_prompt, seed_answer = "Remember the completed tool seed", "SEED_ANSWER_FOR_COMPLETED_TOOL"
    recovery_prompt = "Continue after the earlier tool and interrupted answer"
    marker = workspace / "completed-tool-side-effects"
    token = "COMPLETED_TOOL_SIDE_EFFECT"
    tool_output = "COMPLETED_TOOL_OUTPUT"
    command = (
        f"printf '%s\\n' {shlex.quote(token)} >> {shlex.quote(str(marker))}; printf '%s' {shlex.quote(tool_output)}"
    )
    partial = "PARTIAL_AFTER_COMPLETED_TOOL"
    sandbox_uid = sandbox_runner.destination.target.uid
    thread_id = await _open_thread_with_seed(
        http,
        model,
        spec,
        sandbox_uid,
        sandbox.execution_identity_name,
        seed_prompt=seed_prompt,
        seed_answer=seed_answer,
    )
    await _submit_input(http, thread_id, sandbox_uid, command_id="completed-tool-input", text="Run one completed tool")
    request = await _next_model_request(model)
    await model.reply(request, ShellCall("completed-tool", command))
    continuation = await _next_model_request(model)
    assert any(result.contains(tool_output) for result in continuation.tool_outputs)
    assert marker.read_text().splitlines() == [token]
    await model.hold_after_first_delta(continuation, Text(partial))
    await _stored_events(
        http,
        thread_id,
        until="text_delta",
        matches=lambda entries: any(
            entry.event.WhichOneof("observation") == "text_delta" and entry.event.text_delta.text == partial
            for entry in entries
        ),
    )
    await _wait_for_folded_items(
        history,
        thread_id,
        lambda rows, payloads: (
            any(
                row.item.WhichOneof("completion") == "tool"
                and row.item.tool.succeeded
                and tool_output in _folded_body(payloads, row.item.output_ref)
                for row in rows.values()
            )
            and any(
                row.item.WhichOneof("completion") is None and _folded_body(payloads, row.item.text_ref) == partial
                for row in rows.values()
            )
        ),
    )

    turn_id, before = await _interrupt_and_recover(http, runner, sandbox_runner, thread_id, stop_mode)
    items, chunks = await _folded_items(history, thread_id)
    completed_tools = [
        row
        for row in items.values()
        if row.item.WhichOneof("completion") == "tool" and tool_output in _folded_body(chunks, row.item.output_ref)
    ]
    assert len(completed_tools) == 1
    assert completed_tools[0].item.tool.succeeded
    await _submit_input(http, thread_id, sandbox_uid, command_id="completed-tool-recovery-input", text=recovery_prompt)
    request = await _next_model_request(model)
    recovery_cursor = await _wait_for_conversation_reconciliation(http, runner, thread_id, turn_id, before)
    async with request._exchange as exchange:
        assert seed_prompt in request.user_texts
        assert seed_answer in request.assistant_texts
        items, chunks = await _wait_for_folded_items(
            history,
            thread_id,
            lambda rows, payloads: (
                rows[completed_tools[0].entity_id].revision_cursor >= recovery_cursor
                and rows[completed_tools[0].entity_id].item.recovery
                in {event_pb2.RECOVERY_DISPOSITION_RETAINED, event_pb2.RECOVERY_DISPOSITION_ABSENT}
            ),
        )
        recovered_tool = items[completed_tools[0].entity_id]
        assert recovered_tool.item.WhichOneof("completion") == "tool"
        assert recovered_tool.item.tool.succeeded
        assert tool_output in _folded_body(chunks, recovered_tool.item.output_ref)
        assert any(result.contains(tool_output) for result in request.tool_outputs) == (
            recovered_tool.item.recovery == event_pb2.RECOVERY_DISPOSITION_RETAINED
        )
        assert marker.read_text().splitlines() == [token]
        await exchange.send(*model.stream(request, [Text("COMPLETED_TOOL_RECOVERY_DONE")]))
    await _stored_events(
        http,
        thread_id,
        until="turn_completed",
        matches=lambda entries: _turn_completed_for_command(
            entries, "completed-tool-recovery-input", status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    assert marker.read_text().splitlines() == [token]


async def test_replica_commands_and_history_reads_survive_owner_replica_exit(
    app: AppProcess,
    db_url: str,
    history_service: GoHistoryService,
    sandbox: SandboxCluster,
    gateway_access: GatewayAccess,
    http: httpx.AsyncClient,
    runner: RunningRunner,
    session_dispatcher: SessionDispatcherClient,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
) -> None:
    sandboxes = SandboxesAccess(kubeconfig=sandbox.server.kubeconfig, namespace=sandbox.namespace)
    async with (
        app_process(db_url, history_service, sandboxes=sandboxes, gateway=gateway_access) as survivor,
        httpx.AsyncClient(
            base_url=survivor.url, cookies=survivor.cookies, headers={"Origin": survivor.url}, timeout=60
        ) as survivor_http,
    ):
        thread = UUID(await _create(http, spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))
        await accepted_session(session_dispatcher, thread)
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                response = await survivor_http.get(f"/upstream/app/v1/threads/{thread}")
                assert response.status_code == 200, response.text

        await _submit_input(survivor_http, thread, sandbox.uid, command_id="input-1", text="FIRST_REPLICA_TURN")
        await model.reply(await model.request(), Text("FIRST_REPLICA_TURN"))
        first = await _stored_events(
            survivor_http,
            str(thread),
            until="turn_completed",
            matches=lambda entries: _turn_completed_for_command(
                entries, "input-1", status=event_pb2.TURN_STATUS_COMPLETED
            ),
        )

        await app.process.kill()
        await _submit_input(survivor_http, thread, sandbox.uid, command_id="input-2", text="AFTER_OWNER_EXIT")
        request = await model.request()
        await model.reply(request, Text("AFTER_OWNER_EXIT"))
        seen = await _stored_events(
            survivor_http,
            str(thread),
            until="turn_completed",
            matches=lambda entries: _turn_completed_for_command(
                entries, "input-2", status=event_pb2.TURN_STATUS_COMPLETED
            ),
        )
        assert _turn_completed_for_command(first, "input-1", status=event_pb2.TURN_STATUS_COMPLETED)
        assert _turn_completed_for_command(seen, "input-1", status=event_pb2.TURN_STATUS_COMPLETED)
        assert _turn_completed_for_command(seen, "input-2", status=event_pb2.TURN_STATUS_COMPLETED)
        cursors = [entry.cursor for entry in seen]
        assert cursors == sorted(set(cursors))
        assert [
            entry.event.item_completed.text
            for entry in seen
            if entry.event.WhichOneof("observation") == "item_completed"
            and entry.event.item_completed.WhichOneof("outcome") == "text"
        ] == ["FIRST_REPLICA_TURN", "AFTER_OWNER_EXIT"]
        await runner.restart()
        await _stored_events(survivor_http, str(thread), until="harness_exited")


async def test_open_and_inputs_reach_the_runner_while_history_lags(
    runner: RunningRunner,
    sandbox: SandboxCluster,
    sandbox_runner: SandboxRunner,
    event_logs: SessionHistory,
    http: httpx.AsyncClient,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    session_dispatcher: SessionDispatcherClient,
    history: History,
) -> None:
    """The Dispatcher creates the Session and delivers its inputs, before and after a harness kill, while
    History's ingress is held back."""
    thread_id = UUID(await _create(http, spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))
    await accepted_session(session_dispatcher, thread_id)
    await history.service.settled(thread_id, lambda _summary: True)
    opened_cursor = runner.journal_cursor(str(thread_id))
    assert opened_cursor == 0
    async with history.fence_ingress(thread_id):
        seed_response = await _submit_input(
            http, thread_id, sandbox_runner.destination.target.uid, command_id="seed-before-archive", text="SEED"
        )
        seed = await admitted(
            session_dispatcher, ParseDict(seed_response.json()["dispatch"], session_dispatcher_pb2.Dispatch())
        )
        assert await event_logs.read_watermark(thread_id) == 0
        await model.reply(await _next_model_request(model), Text("SEED_REPLY"))
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(20), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                (session,) = await sandbox_runner.list_sessions()
                assert runner.journal_cursor(str(thread_id)) > seed.admission.cursor
                assert not session.active_turn_id

        if spec.placement.environment_hosted.harness == session_pb2.HARNESS_CLAUDE:
            await wait_for_claude_transcript(
                spec, str(thread_id), runner.journal_entries(str(thread_id)), runner.state_dir, "SEED_REPLY"
            )
        await _kill_harness(runner, sandbox_runner, thread_id)
        # The native process exited while History stayed behind; later input prepares it again.
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(10), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                (summary,) = await sandbox_runner.list_sessions()
                assert summary.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
        receipt_response = await _submit_input(
            http, thread_id, sandbox_runner.destination.target.uid, command_id="after-archive-lag", text="CONTINUE"
        )
        receipt = await admitted(
            session_dispatcher, ParseDict(receipt_response.json()["dispatch"], session_dispatcher_pb2.Dispatch())
        )
        assert receipt.admission.cursor > opened_cursor
        await model.reply(await _next_model_request(model), Text("CONTINUED"))
        control_cursor = 0
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(20), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                (session,) = await sandbox_runner.list_sessions()
                assert runner.journal_cursor(str(thread_id)) > receipt.admission.cursor
                assert not session.active_turn_id
                control_cursor = runner.journal_cursor(str(thread_id))
        # Runner progress is visible in the local journal while the ingress transaction
        # waits on the History row; the app archive remains behind until the lock is released.
        # This cursor is a controlled prefix, not a quiescence barrier: Claude can emit its native
        # command_lifecycle completed frame after the result has already completed the turn.
        assert await event_logs.last_cursor(thread_id) == 0

    async for attempt in AsyncRetrying(
        stop=stop_after_delay(20), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
    ):
        with attempt:
            assert runner.journal_cursor(str(thread_id)) >= control_cursor
            assert await event_logs.read_watermark(thread_id) >= control_cursor
            assert await event_logs.last_cursor(thread_id) >= control_cursor
            archived = await event_logs.events(thread_id, limit=1000)
            assert seed.admission in archived
            assert receipt.admission in archived

            dispatches = (seed, receipt)
            confirmations = []
            for dispatch in dispatches:
                command_id = dispatch.admission.event.command_admitted.command.command_id
                matched = [
                    entry.event.harness_user_message_confirmed
                    for entry in archived
                    if entry.event.HasField("harness_user_message_confirmed")
                    and command_id in entry.event.harness_user_message_confirmed.origin_command_ids
                ]
                assert len(matched) == 1
                confirmations.extend(matched)

            completed_turn_ids = [
                entry.event.turn_completed.turn_id for entry in archived if entry.event.HasField("turn_completed")
            ]
            assert len(completed_turn_ids) == 2
            assert len(set(completed_turn_ids)) == 2
            assert {confirmation.turn_id for confirmation in confirmations} == set(completed_turn_ids)


# History settlement can remove streamed entries after their paired completion is archived.
_SETTLEABLE = frozenset({"native", "text_delta", "tool_arguments_delta", "tool_output_delta"})


async def _history_until(
    reader: SessionEventReader,
    predicate: Callable[[event_log_pb2.EventEntry, list[event_log_pb2.EventEntry]], bool],
    *,
    after_cursor: int = 0,
) -> list[event_log_pb2.EventEntry]:
    async with asyncio.timeout(45):
        while True:
            entries = [entry for entry in reader.entries if entry.cursor > after_cursor]
            for index, entry in enumerate(entries):
                prefix = entries[: index + 1]
                if predicate(entry, prefix):
                    return prefix
            await reader.wait_for_next_page()
            await reader.read_page()


def _input(label: str, text: str) -> command_pb2.Command:
    return command_pb2.Command(command_id=f"{label}-{uuid4()}", submit_input=command_pb2.SubmitInput(text=text))


async def _submit_history_input(
    dispatcher: SessionDispatcherClient, thread_id: UUID, sandbox: SandboxCluster, command: command_pb2.Command
) -> None:
    answer = await dispatcher.submit_input(
        str(thread_id), command.command_id, sandbox.name, sandbox.uid, command.submit_input.text
    )
    assert (answer.command_id, answer.operation) == (command.command_id, command_pb2.OPERATION_SUBMIT_INPUT)


async def _turn_status(client: Client, thread_id: UUID, status: str) -> None:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(45), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            assert (await client.thread(thread_id)).last_turn_status == status


def _ordered(entries: list[event_log_pb2.EventEntry]) -> None:
    cursors = [entry.cursor for entry in entries]
    assert cursors == sorted(set(cursors)), cursors


def _same_log(one: list[event_log_pb2.EventEntry], other: list[event_log_pb2.EventEntry]) -> None:
    """Independent reads agree on shared retained entries after settlement corrections."""
    held = {entry.cursor: entry.SerializeToString(deterministic=True) for entry in other}
    assert [entry.SerializeToString(deterministic=True) for entry in one if entry.cursor in held] == [
        held[entry.cursor] for entry in one if entry.cursor in held
    ]
    assert _retained(one) == _retained(other)


def _settleable(entry: event_log_pb2.EventEntry) -> bool:
    return entry.event.WhichOneof("observation") in _SETTLEABLE


def _retained(entries: list[event_log_pb2.EventEntry]) -> list[bytes]:
    return [entry.SerializeToString(deterministic=True) for entry in entries if not _settleable(entry)]


def _texts(entries: list[event_log_pb2.EventEntry]) -> list[str]:
    return [
        entry.event.item_completed.text
        for entry in entries
        if entry.event.WhichOneof("observation") == "item_completed"
        and entry.event.item_completed.WhichOneof("outcome") == "text"
    ]


@pytest.mark.usefixtures("runner")
async def test_every_history_reader_observes_the_same_log_and_resume_uses_the_observed_cursor(
    http: httpx.AsyncClient,
    session_dispatcher: SessionDispatcherClient,
    sandbox: SandboxCluster,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    """Independent readers resume at observed cursors; command IDs remain idempotent."""
    client = Client(http)
    thread_id = UUID(await _create(http, spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))
    first_reader = SessionEventReader(client, thread_id)
    second_reader = SessionEventReader(client, thread_id)

    command = _input("test-history-first", "Reply with exactly: HISTORY_FIRST")
    await _submit_history_input(session_dispatcher, thread_id, sandbox, command)
    with pytest.raises(ServiceError) as reused:
        await session_dispatcher.submit_input(
            str(thread_id), command.command_id, sandbox.name, sandbox.uid, "Something else"
        )
    assert reused.value.code == grpc.StatusCode.ALREADY_EXISTS
    await _submit_history_input(session_dispatcher, thread_id, sandbox, command)
    request = await model.request()
    assert request.user_texts[-1] == command.submit_input.text
    await model.reply(request, Text("HISTORY_FIRST"))

    first = await _history_until(
        first_reader,
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    _ordered(first)
    terminal = first[-1]
    assert terminal.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    assert _texts(first) == ["HISTORY_FIRST"]
    assert [
        entry.event.command_admitted.command.command_id
        for entry in first
        if entry.event.WhichOneof("observation") == "command_admitted"
    ] == [command.command_id]
    assert all(entry.origin.source_id for entry in first)
    assert any(entry.event.WhichOneof("observation") == "native" for entry in first)

    replayed = await _history_until(
        second_reader,
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    _same_log(first, replayed)

    next_command = _input("test-history-second", "Reply with exactly: HISTORY_SECOND")
    await _submit_history_input(session_dispatcher, thread_id, sandbox, next_command)
    request = await model.request()
    assert request.user_texts[-1] == next_command.submit_input.text
    await model.reply(request, Text("HISTORY_SECOND"))
    on_first, on_second = await asyncio.gather(
        _history_until(
            first_reader,
            lambda _entry, prefix: _turn_completed_for_command(
                prefix, next_command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
            ),
            after_cursor=terminal.cursor,
        ),
        _history_until(
            second_reader,
            lambda _entry, prefix: _turn_completed_for_command(
                prefix, next_command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
            ),
            after_cursor=terminal.cursor,
        ),
    )
    _ordered(on_first)
    _same_log(on_first, on_second)
    assert on_first[0].cursor > terminal.cursor
    assert _texts(on_first) == ["HISTORY_SECOND"]

    # The page which contained the first completion may also have covered later entries. A fresh
    # reader resumes from that exact terminal entry, not from the page's broader coverage cursor.
    resumed_reader = SessionEventReader(client, thread_id, after_cursor=terminal.cursor)
    resumed = await _history_until(
        resumed_reader,
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, next_command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    _same_log(on_first, resumed)

    archived = await _history_until(
        SessionEventReader(client, thread_id),
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, next_command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    stable_pair = next(
        (one, other) for one, other in itertools.pairwise(archived) if not (_settleable(one) or _settleable(other))
    )
    cut, following = stable_pair
    reconnect = SessionEventReader(client, thread_id, after_cursor=cut.cursor)
    following_rows = await _history_until(reconnect, lambda entry, _prefix: entry.cursor == following.cursor)
    assert following_rows == [following]


@pytest.mark.usefixtures("runner")
async def test_unwatched_turns_are_archived_and_a_failed_turn_leaves_the_next_input_its_own_turn(
    http: httpx.AsyncClient,
    session_dispatcher: SessionDispatcherClient,
    sandbox: SandboxCluster,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    """No history reader is open while either turn runs; the runner archives both outcomes."""
    client = Client(http)
    thread_id = UUID(await _create(http, spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))

    failing = _input("test-failing-input", "Reply with exactly: MODEL_HTTP_ERROR")
    await _submit_history_input(session_dispatcher, thread_id, sandbox, failing)
    for _ in range(3):
        request = await model.request()
        assert request.user_texts[-1] == failing.submit_input.text
        await model.http_error(request)
    await _turn_status(client, thread_id, "TURN_STATUS_FAILED")

    failed = await _history_until(
        SessionEventReader(client, thread_id),
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, failing.command_id, status=event_pb2.TURN_STATUS_FAILED
        ),
    )
    _ordered(failed)
    failed_terminal = failed[-1]
    assert failed_terminal.event.turn_completed.status == event_pb2.TURN_STATUS_FAILED
    assert [
        entry.event.command_admitted.command.command_id
        for entry in failed
        if entry.event.WhichOneof("observation") == "command_admitted"
    ] == [failing.command_id]
    assert any(entry.event.WhichOneof("observation") == "native" for entry in failed)

    reloaded = await _history_until(
        SessionEventReader(client, thread_id),
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, failing.command_id, status=event_pb2.TURN_STATUS_FAILED
        ),
    )
    _same_log(failed, reloaded)

    follow_up = _input("test-follow-up-input", "Reply with exactly: AFTER_HTTP_ERROR_OK")
    await _submit_history_input(session_dispatcher, thread_id, sandbox, follow_up)
    request = await model.request()
    assert request.user_texts[-1] == follow_up.submit_input.text
    await model.reply(request, Text("AFTER_HTTP_ERROR_OK"))
    await _turn_status(client, thread_id, "TURN_STATUS_COMPLETED")

    resumed = await _history_until(
        SessionEventReader(client, thread_id, after_cursor=failed_terminal.cursor),
        lambda _entry, prefix: _turn_completed_for_command(
            prefix, follow_up.command_id, status=event_pb2.TURN_STATUS_COMPLETED
        ),
    )
    assert resumed[-1].event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    assert resumed[-1].event.turn_completed.turn_id != failed_terminal.event.turn_completed.turn_id
    assert [
        entry.event.command_admitted.command.command_id
        for entry in resumed
        if entry.event.WhichOneof("observation") == "command_admitted"
    ] == [follow_up.command_id]
    assert _texts(resumed) == ["AFTER_HTTP_ERROR_OK"]


@pytest.mark.usefixtures("runner")
async def test_standing_instructions_reach_only_the_session_that_set_them(
    http: httpx.AsyncClient,
    session_dispatcher: SessionDispatcherClient,
    sandbox: SandboxCluster,
    spec: session_pb2.SessionSpec,
    model: ScriptedModel,
) -> None:
    instruction = "The standing instruction for this session is to end each reply with CHECKSUM_MARKER."
    instructed_spec = session_pb2.SessionSpec()
    instructed_spec.CopyFrom(spec)
    instructed_spec.instructions = instruction
    instructed = UUID(await _create(http, instructed_spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))
    control = UUID(await _create(http, spec, uuid4(), sandbox.uid, sandbox.execution_identity_name))
    client = Client(http)

    async def check(thread_id: UUID, *, has_instruction: bool) -> None:
        command = _input(str(uuid4()), "In one sentence, explain what a checksum is.")
        await _submit_history_input(session_dispatcher, thread_id, sandbox, command)
        request = await model.request()
        assert command.submit_input.text in request.user_texts
        assert (instruction in request.system_text) == has_instruction
        answer = "A checksum detects corrupted data." + (" CHECKSUM_MARKER" if has_instruction else "")
        await model.reply(request, Text(answer))
        rows = await _history_until(
            SessionEventReader(client, thread_id),
            lambda _entry, prefix: _turn_completed_for_command(
                prefix, command.command_id, status=event_pb2.TURN_STATUS_COMPLETED
            ),
        )
        assert _texts(rows) == [answer]

    await check(instructed, has_instruction=True)
    await check(control, has_instruction=False)


if __name__ == "__main__":
    pytest_bazel.main()
