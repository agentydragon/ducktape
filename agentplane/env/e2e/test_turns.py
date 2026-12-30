"""Turns through the runner: one script per scenario, run against both harnesses."""

from __future__ import annotations

import asyncio
import json
from collections.abc import Callable
from pathlib import Path

import pytest
import pytest_bazel

from agentplane.env.e2e.testing import events
from agentplane.env.e2e.testing.driver import RunnerDriver, SessionFollow, SessionSealedError
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.testing.scripted_model import Reasoning, ScriptedModel, ShellCall, Text

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

NOTICE = (
    'Agentplane inbox notice: {"inbox_id":"11111111-1111-4111-8111-111111111111",'
    '"acknowledged_at_preparation":6,"through_at_preparation":9}'
)
WAIT_COMMAND = "touch waiting; while [ ! -f release ]; do sleep 0.05; done; echo wait_finished"


async def _admit_during_tool(
    driver: RunnerDriver, session: SessionFollow, model: ScriptedModel, workspace: Path
) -> str:
    # The attach snapshot stays idle even as the live host reports an active turn.
    assert not session.attached.active_turn_id
    await session.submit_input("input-1", "Wait with the shell, then reply.")
    request = await model.request()
    assert all(NOTICE not in text for text in request.user_texts)
    await model.reply(request, ShellCall("call_test_1", WAIT_COMMAND))
    await session.until(events.is_kind("tool_arguments"))
    async with asyncio.timeout(15):
        while True:
            if (workspace / "waiting").exists():
                break
            await asyncio.sleep(0.05)
    turn = events.of_kind(session.seen, "turn_started")[-1].event.turn_started.turn_id
    assert turn
    await session.submit_input("input-2", NOTICE)
    admitted = await session.until(
        lambda entry: (
            events.kind(entry) == "command_admitted" and entry.event.command_admitted.command.command_id == "input-2"
        )
    )
    assert admitted.event.command_admitted.command.submit_input.text == NOTICE
    (host,) = [row for row in await driver.list_sessions() if row.session_id == session.attached.session_id]
    assert host.active_turn_id == turn
    return turn


async def _until_claude_queued(session: SessionFollow, *texts: str) -> None:
    """Read until Claude reports queuing the input sent with each of `texts`.

    A tool result carries only the inputs Claude has queued when the tool finishes. Admission is not enough:
    the Runtime writes the input to Claude after admitting it."""
    sent: dict[str, str] = {}
    queued: set[str] = set()

    def note(entry: event_log_pb2.EventEntry) -> bool:
        if events.kind(entry) == "native":
            frame = json.loads(entry.event.native.line)
            if entry.event.native.direction == event_pb2.DIRECTION_TO_HARNESS and frame["type"] == "user":
                if (text := frame["message"]["content"]) in texts:
                    sent[text] = frame["uuid"]
            elif frame["type"] == "command_lifecycle" and frame["state"] == "queued":
                queued.add(frame["command_uuid"])
        return sent.keys() == set(texts) and set(sent.values()) <= queued

    if not any(note(entry) for entry in session.seen):
        await session.until(note)


async def test_one_turn_streams_reasoning_and_text(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("turn-1", spec=spec)
    assert session.attached.harness_state == session_pb2.HARNESS_STATE_STOPPED
    assert session.attached.active_turn_id == ""
    await session.submit_input("input-1", "Reply with exactly: BASELINE_OK")
    started = await session.until(events.is_kind("harness_started"))
    assert not started.event.harness_started.resumed

    request = await model.request()
    assert request.streaming
    assert request.user_texts[-1] == "Reply with exactly: BASELINE_OK"
    await model.reply(request, Reasoning("brief"), Text("BASELINE_OK"))

    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    seen = session.seen
    (turn,) = events.of_kind(seen, "turn_started")
    assert turn.event.turn_started.turn_id == done.event.turn_completed.turn_id
    (admitted,) = events.of_kind(seen, "command_admitted")
    (confirmed,) = events.of_kind(seen, "harness_user_message_confirmed")
    assert admitted.event.command_admitted.command.command_id == "input-1"
    assert confirmed.event.harness_user_message_confirmed.origin_command_ids == ["input-1"]
    assert confirmed.event.harness_user_message_confirmed.text == "Reply with exactly: BASELINE_OK"
    assert confirmed.event.harness_user_message_confirmed.turn_id == turn.event.turn_started.turn_id
    assert admitted.cursor < confirmed.cursor < done.cursor

    (reasoning,) = events.items(seen, event_pb2.ITEM_KIND_REASONING)
    assert events.streamed_text(seen, reasoning) == "brief"
    assert events.completed(seen, reasoning).text == "brief"
    (text,) = events.items(seen, event_pb2.ITEM_KIND_ASSISTANT_TEXT)
    assert events.streamed_text(seen, text) == "BASELINE_OK"
    assert events.completed(seen, text).text == "BASELINE_OK"
    assert not events.items(seen, event_pb2.ITEM_KIND_TOOL_CALL)
    events.assert_contiguous(seen)
    events.assert_sourced(seen)
    assert {entry.event.native.direction for entry in events.of_kind(seen, "native")} == {
        event_pb2.DIRECTION_TO_HARNESS,
        event_pb2.DIRECTION_FROM_HARNESS,
    }


async def test_effort_change_is_confirmed_and_used_by_next_model_request(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    if spec.placement.environment_hosted.harness == session_pb2.HARNESS_CLAUDE:
        # Haiku rejects the native effort setting before a model request; use an effort-capable model.
        spec.model = "agentplane-test/claude-opus-4-6"
        model.model = spec.model
    session = await driver.attach("effort-change-1", spec=spec)
    assert session.attached.spec.reasoning_effort == "low"
    for index, effort in enumerate(("high", "low"), start=1):
        command_id = f"effort-{index}"
        await session.change_reasoning_effort(command_id, effort)
        admitted = await session.until(events.is_kind("command_admitted"))
        assert admitted.event.command_admitted.command.command_id == command_id
        assert admitted.event.command_admitted.command.change_reasoning_effort.effort == effort
        if spec.placement.environment_hosted.harness == session_pb2.HARNESS_CLAUDE:
            # Claude's settings control response is the proof. Merely sending it is not.
            changed = await session.until(events.is_kind("reasoning_effort_changed"))
            assert changed.event.reasoning_effort_changed.command_id == command_id
            assert changed.event.source_sequences
        await session.submit_input(f"input-{index}", f"Reply with exactly: EFFORT_{index}_OK")
        request = await model.request()
        assert request.effort == effort
        await model.reply(request, Text(f"EFFORT_{index}_OK"))
        if spec.placement.environment_hosted.harness == session_pb2.HARNESS_CODEX:
            # The matched turn/start answer, not command admission, settles Codex's effect.
            changed = await session.until(events.is_kind("reasoning_effort_changed"))
            assert changed.event.reasoning_effort_changed.command_id == command_id
            assert changed.event.source_sequences
        assert changed.event.reasoning_effort_changed.effort == effort
        await session.until(events.turn_completed)
    events.assert_sourced(session.seen)


async def test_tool_call_reports_arguments_and_result(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("tool-1", spec=spec)
    await session.submit_input("input-1", "Run the tool and report TOOL_DONE.")

    request = await model.request()
    await model.reply(request, ShellCall("call_test_1", "printf TOOL_OUTPUT"))
    request = await model.request()
    (output,) = request.tool_outputs
    assert output.call_id == "call_test_1"
    assert output.contains("TOOL_OUTPUT")
    await model.reply(request, Text("TOOL_DONE"))

    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    seen = session.seen
    (call,) = events.items(seen, event_pb2.ITEM_KIND_TOOL_CALL)
    (started,) = [entry for entry in events.of_kind(seen, "item_started") if entry.event.item_started.item_id == call]
    assert started.event.item_started.tool_name
    assert "printf TOOL_OUTPUT" in json.dumps(json.loads(events.tool_arguments(seen, call)))
    result = events.completed(seen, call)
    assert result.HasField("tool")
    assert result.tool.succeeded
    (text,) = events.items(seen, event_pb2.ITEM_KIND_ASSISTANT_TEXT)
    assert events.completed(seen, text).text == "TOOL_DONE"
    assert [events.kind(entry) for entry in seen if events.kind(entry) in ("item_started", "turn_completed")] == [
        "item_started",
        "item_started",
        "turn_completed",
    ]
    events.assert_sourced(seen)


@pytest.mark.parametrize("partial", [False, True], ids=["exhausted-before-content", "retry-after-visible-text"])
async def test_model_connection_loss_through_runner(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec, partial: bool
) -> None:
    """Pin native retries, runner outcomes, and a later input in the same session."""
    session = await driver.attach(f"model-failure-{partial}", spec=spec)
    await session.submit_input("first-input", "Reply with exactly: FIRST_OK")
    # Both runner adapters cap retries at two; see the native
    # native/*/test_connection_loss.py for the raw retry frames.
    attempts = 2 if partial else 3
    for attempt in range(attempts):
        request = await model.request()
        assert request.user_texts[-1] == "Reply with exactly: FIRST_OK"
        if partial and attempt == 1:
            await model.reply(request, Text("FIRST_OK"))
        else:
            await model.drop_connection(request, after_text="ABANDONED_PARTIAL" if partial else None)

    first = await session.until(events.turn_completed)
    assert first.event.turn_completed.status == (
        event_pb2.TURN_STATUS_COMPLETED if partial else event_pb2.TURN_STATUS_FAILED
    )
    (admitted,) = events.of_kind(session.seen, "command_admitted")
    assert admitted.event.command_admitted.command.command_id == "first-input"
    assert len(events.of_kind(session.seen, "harness_user_message_confirmed")) == 1
    assert len(events.of_kind(session.seen, "turn_completed")) == 1
    assert model.request_count == attempts
    assert events.of_kind(session.seen, "native")

    await session.submit_input("follow-up", "Reply with exactly: AFTER_ERROR_OK")
    request = await model.request()
    assert request.user_texts[-1] == "Reply with exactly: AFTER_ERROR_OK"
    await model.reply(request, Text("AFTER_ERROR_OK"))
    recovered = await session.until(events.turn_completed)
    assert recovered.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    assert recovered.event.turn_completed.turn_id != first.event.turn_completed.turn_id
    assert [
        entry.event.command_admitted.command.command_id for entry in events.of_kind(session.seen, "command_admitted")
    ] == ["first-input", "follow-up"]
    events.assert_contiguous(session.seen)
    events.assert_sourced(session.seen)


async def test_model_http_error_through_runner(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    """HTTP failure is a failed turn, not a lost admission or a reason to resend input."""
    session = await driver.attach("http-error", spec=spec)
    await session.submit_input("first-input", "Reply with exactly: HTTP_ERROR")
    for _ in range(3):
        request = await model.request()
        assert request.user_texts[-1] == "Reply with exactly: HTTP_ERROR"
        await model.http_error(request)
    failed = await session.until(events.turn_completed)
    assert failed.event.turn_completed.status == event_pb2.TURN_STATUS_FAILED
    assert len(events.of_kind(session.seen, "harness_user_message_confirmed")) == 1
    assert events.of_kind(session.seen, "native")
    await session.submit_input("second-input", "Reply with exactly: AFTER_HTTP_ERROR_OK")
    request = await model.request()
    assert request.user_texts[-1] == "Reply with exactly: AFTER_HTTP_ERROR_OK"
    await model.reply(request, Text("AFTER_HTTP_ERROR_OK"))
    success = await session.until(events.turn_completed)
    assert success.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    assert success.event.turn_completed.turn_id != failed.event.turn_completed.turn_id
    assert [
        entry.event.command_admitted.command.command_id for entry in events.of_kind(session.seen, "command_admitted")
    ] == ["first-input", "second-input"]
    events.assert_contiguous(session.seen)
    events.assert_sourced(session.seen)


async def test_failed_tool_is_reported_as_failed(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("tool-2", spec=spec)
    await session.submit_input("input-1", "Run the failing tool.")

    request = await model.request()
    await model.reply(request, ShellCall("call_test_1", "sh -c 'printf failing; exit 23'"))
    request = await model.request()
    (output,) = request.tool_outputs
    assert output.contains("failing")
    await model.reply(request, Text("SEEN_FAILURE"))

    await session.until(events.turn_completed)
    (call,) = events.items(session.seen, event_pb2.ITEM_KIND_TOOL_CALL)
    assert not events.completed(session.seen, call).tool.succeeded


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CODEX])
async def test_codex_input_during_a_turn_joins_it(
    driver: RunnerDriver, model: ScriptedModel, workspace: Path, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("join-1", spec=spec)
    turn = await _admit_during_tool(driver, session, model, workspace)
    (workspace / "release").touch()
    confirmed = await session.until(
        lambda entry: (
            events.kind(entry) == "harness_user_message_confirmed"
            and entry.event.harness_user_message_confirmed.origin_command_ids == ["input-2"]
        )
    )
    assert confirmed.event.harness_user_message_confirmed.turn_id == turn

    request = await model.request()
    assert request.tool_outputs[0].contains("wait_finished")
    assert any(NOTICE in text for text in request.user_texts) or any(
        output.contains(NOTICE) for output in request.tool_outputs
    )
    await model.reply(request, Text("done"))

    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    assert len(events.of_kind(session.seen, "turn_started")) == 1
    assert [
        entry.event.harness_user_message_confirmed.origin_command_ids
        for entry in events.of_kind(session.seen, "harness_user_message_confirmed")
    ] == [["input-1"], ["input-2"]]


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CLAUDE])
async def test_claude_inputs_during_a_tool_are_confirmed_from_the_started_cohort(
    driver: RunnerDriver, model: ScriptedModel, workspace: Path, spec: session_pb2.SessionSpec
) -> None:
    """Claude folds active-turn inputs into its tool-result continuation, without a user echo."""
    session = await driver.attach("claude-tool-input-1", spec=spec)
    turn = await _admit_during_tool(driver, session, model, workspace)
    third = "Reply ONLY THIRD_INPUT_OBSERVED after your current work."
    await session.submit_input("input-3", third)
    await _until_claude_queued(session, NOTICE, third)
    (workspace / "release").touch()

    request = await model.request()
    assert request.tool_outputs[0].contains("wait_finished")
    assert request.tool_outputs[0].contains(NOTICE)
    assert request.tool_outputs[0].contains("THIRD_INPUT_OBSERVED")
    await model.reply(request, Text("done"))

    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED
    confirmations = events.of_kind(session.seen, "harness_user_message_confirmed")
    assert [entry.event.harness_user_message_confirmed.origin_command_ids for entry in confirmations] == [
        ["input-1"],
        ["input-2", "input-3"],
    ]
    assert confirmations[-1].event.harness_user_message_confirmed.text == f"{NOTICE}\n{third}"
    assert confirmations[-1].event.harness_user_message_confirmed.turn_id == turn
    assert len(confirmations[-1].event.source_sequences) == 3  # tool result, then Claude's two lifecycle starts.


async def test_model_change_then_input_is_admitted_without_waiting_for_model_effect(
    driver: RunnerDriver, model: ScriptedModel, harness: session_pb2.Harness, spec: session_pb2.SessionSpec
) -> None:
    """The next input may follow model admission; the harness evidence still defines the effect."""
    session = await driver.attach("switch-model-1", spec=spec)
    selected = (
        "agentplane-switched/claude-haiku-4-5-20251001"
        if harness == session_pb2.HARNESS_CLAUDE
        else "agentplane-switched-model"
    )
    await session.change_model("switch-1", selected)
    await session.submit_input("input-1", "Reply with exactly: SWITCHED_MODEL_OK")
    request = await model.request()
    assert request.model == selected
    assert request.user_texts == ["Reply with exactly: SWITCHED_MODEL_OK"]
    await model.reply(request, Text("SWITCHED_MODEL_OK"))
    changed = await session.until(events.is_kind("model_changed"))
    assert changed.event.model_changed.model == selected
    started = await session.until(events.is_kind("turn_started"))
    assert started.event.turn_started.model == selected
    await session.until(events.turn_completed)
    assert [
        entry.event.command_admitted.command.command_id for entry in events.of_kind(session.seen, "command_admitted")
    ] == ["switch-1", "input-1"]


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CLAUDE])
async def test_claude_active_turn_model_command_has_a_native_causal_outcome(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    """Claude's set-model control request can settle while a model request is still active."""
    session = await driver.attach("switch-model-active-1", spec=spec)
    await session.submit_input("input-1", "Wait; do not answer early.")
    request = await model.request()
    await model.hold(request)
    confirmed = await session.until(events.is_kind("harness_user_message_confirmed"))
    selected = "agentplane-switched/claude-haiku-4-5-20251001"
    await session.change_model("switch-active", selected)
    admitted = await session.until(events.is_kind("command_admitted"))
    assert admitted.event.command_admitted.command.command_id == "switch-active"

    await session.interrupt_turn("interrupt-active", confirmed.event.harness_user_message_confirmed.turn_id)
    interrupted = await session.until(events.turn_completed)
    assert interrupted.event.turn_completed.status == event_pb2.TURN_STATUS_INTERRUPTED

    def is_outcome(entry: event_log_pb2.EventEntry) -> bool:
        return events.kind(entry) == "model_changed" and entry.event.model_changed.command_id == "switch-active"

    seen = [entry for entry in session.seen if is_outcome(entry)]
    outcome = seen[-1] if seen else await session.until(is_outcome)
    assert events.kind(outcome) == "model_changed"


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CODEX])
async def test_codex_active_turn_model_command_takes_effect_on_its_next_turn_start(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    """Codex cannot select a model until its later turn/start response proves that selection."""
    session = await driver.attach("switch-model-active-1", spec=spec)
    await session.submit_input("input-1", "Wait; do not answer early.")
    request = await model.request()
    await model.hold(request)
    confirmed = await session.until(events.is_kind("harness_user_message_confirmed"))
    selected = "agentplane-switched-model"
    await session.change_model("switch-active", selected)
    admitted = await session.until(events.is_kind("command_admitted"))
    assert admitted.event.command_admitted.command.command_id == "switch-active"

    await session.interrupt_turn("interrupt-active", confirmed.event.harness_user_message_confirmed.turn_id)
    interrupted = await session.until(events.turn_completed)
    assert interrupted.event.turn_completed.status == event_pb2.TURN_STATUS_INTERRUPTED

    await session.submit_input("input-2", "Reply with exactly: ACTIVE_MODEL_OK")
    request = await model.request()
    assert request.model == selected
    await model.reply(request, Text("ACTIVE_MODEL_OK"))
    changed = await session.until(events.is_kind("model_changed"))
    assert changed.event.model_changed.command_id == "switch-active"
    assert changed.event.model_changed.model == selected
    await session.until(events.turn_completed)


async def test_interrupt_ends_the_turn_as_interrupted(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("interrupt-1", spec=spec)
    await session.submit_input("input-1", "Wait; do not answer early.")

    request = await model.request()
    await model.hold(request)
    confirmed = await session.until(events.is_kind("harness_user_message_confirmed"))
    await session.interrupt_turn("interrupt-1", confirmed.event.harness_user_message_confirmed.turn_id)

    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_INTERRUPTED
    assert done.event.turn_completed.interrupted_by_command_id == "interrupt-1"
    assert not done.event.turn_completed.ended_by_teardown
    assert not events.of_kind(session.seen, "item_completed")

    await session.submit_input("input-2", "Reply with exactly: AFTER_INTERRUPT_OK")
    request = await model.request()
    assert request.user_texts[-1] == "Reply with exactly: AFTER_INTERRUPT_OK"
    await model.reply(request, Text("AFTER_INTERRUPT_OK"))
    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED


async def test_a_seal_interrupts_the_active_turn_and_records_that_teardown_ended_it(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("seal-interrupt-1", spec=spec)
    await session.submit_input("input-1", "Wait; do not answer early.")
    await model.hold(await model.request())
    await session.until(events.is_kind("harness_user_message_confirmed"))

    await driver.quiesce()
    with pytest.raises(SessionSealedError):
        await session.until(lambda _: False)

    (done,) = events.of_kind(session.seen, "turn_completed")
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_INTERRUPTED
    assert done.event.turn_completed.ended_by_teardown
    assert not done.event.turn_completed.interrupted_by_command_id
    assert events.of_kind(session.seen, "harness_exited")[-1].cursor > done.cursor


async def test_the_environment_is_busy_while_a_turn_runs_and_idle_after_it_ends(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    control = driver.gateway.control
    session = await driver.attach("busy-1", spec=spec)
    await control.wait_for_idleness(idle=True)

    await session.submit_input("input-1", "Reply with exactly: BUSY_OK")
    request = await model.request()
    await control.wait_for_idleness(idle=False)
    await model.reply(request, Text("BUSY_OK"))
    await session.until(events.turn_completed)
    await control.wait_for_idleness(idle=True)


async def _interrupt_and_reconcile(session: SessionFollow) -> event_pb2.ConversationReconciled:
    turn_id = events.of_kind(session.seen, "turn_started")[-1].event.turn_started.turn_id
    await session.interrupt_turn("interrupt-thinking", turn_id)
    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_INTERRUPTED
    return (await session.until(events.is_kind("conversation_reconciled"))).event.conversation_reconciled


async def _reasoning_replayed_next_turn(session: SessionFollow, model: ScriptedModel) -> list[str]:
    """Run a turn after the interrupt; the reasoning its model request carries from the one before."""
    await session.submit_input("input-2", "Reply with exactly: AFTER_INTERRUPT_OK")
    request = await model.request()
    await model.reply(request, Text("AFTER_INTERRUPT_OK"))
    await session.until(events.turn_completed)
    return request.reasoning_texts


def _dispositions(reconciled: event_pb2.ConversationReconciled) -> dict[str, event_pb2.RecoveryDisposition]:
    return {item.item_id: item.disposition for item in reconciled.items}


def _is_streamed(words: str) -> Callable[[event_log_pb2.EventEntry], bool]:
    return lambda entry: events.kind(entry) == "text_delta" and entry.event.text_delta.text == words


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CLAUDE])
async def test_claude_interrupt_right_after_thinking_reports_it_absent_and_does_not_replay_it(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    """Claude keeps a thinking block only beside another block of its message, which the interrupt
    came too early to write; `env/native/claude/test_turns.py` pins that on the real binary."""
    session = await driver.attach("interrupt-thinking-1", spec=spec)
    await session.submit_input("input-1", "Think, then answer.")
    await model.hold_through(
        await model.request(),
        [Reasoning("DROPPED_THOUGHT"), Text("NEVER_SENT")],
        lambda event: event.kind == "content_block_stop",
    )
    await session.until(events.is_kind("item_completed"))

    reconciled = await _interrupt_and_reconcile(session)

    (thought,) = events.items(session.seen, event_pb2.ITEM_KIND_REASONING)
    assert _dispositions(reconciled) == {thought: event_pb2.RECOVERY_DISPOSITION_ABSENT}
    assert await _reasoning_replayed_next_turn(session, model) == []


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CLAUDE])
async def test_claude_interrupt_after_thinking_and_some_text_keeps_the_thinking(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("interrupt-thinking-2", spec=spec)
    await session.submit_input("input-1", "Think, then answer.")
    await model.hold_through(
        await model.request(),
        [Reasoning("KEPT_THOUGHT"), Text("PARTIAL_ANSWER")],
        lambda event: event.kind == "text_delta",
    )
    await session.until(_is_streamed("PARTIAL_ANSWER"))

    reconciled = await _interrupt_and_reconcile(session)

    (thought,) = events.items(session.seen, event_pb2.ITEM_KIND_REASONING)
    assert _dispositions(reconciled)[thought] == event_pb2.RECOVERY_DISPOSITION_RETAINED
    assert await _reasoning_replayed_next_turn(session, model) == ["KEPT_THOUGHT"]


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CLAUDE])
async def test_claude_interrupt_after_thinking_and_a_tool_call_keeps_the_thinking(
    driver: RunnerDriver, model: ScriptedModel, spec: session_pb2.SessionSpec
) -> None:
    session = await driver.attach("interrupt-thinking-3", spec=spec)
    await session.submit_input("input-1", "Think, then run the shell.")
    # Only shell builtins: the harness's tool environment has no external commands.
    await model.reply(await model.request(), Reasoning("KEPT_THOUGHT"), ShellCall("call_test_1", "while :; do :; done"))
    await session.until(events.is_kind("tool_arguments"))

    reconciled = await _interrupt_and_reconcile(session)

    (thought,) = events.items(session.seen, event_pb2.ITEM_KIND_REASONING)
    assert _dispositions(reconciled)[thought] == event_pb2.RECOVERY_DISPOSITION_RETAINED
    assert await _reasoning_replayed_next_turn(session, model) == ["KEPT_THOUGHT"]


if __name__ == "__main__":
    pytest_bazel.main()
