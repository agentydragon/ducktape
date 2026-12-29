"""Offline system test driver startup and terminal-result checks, not deployed harness evidence."""

import asyncio
from collections.abc import AsyncIterator, Callable
from unittest.mock import create_autospec
from uuid import UUID, uuid4

import httpx
import pytest
import pytest_bazel

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import command_pb2, event_pb2, session_pb2
from agentplane.system_tests.driver import agent as agent_module
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, Agent, scripted_turn_with_admission_and_history
from agentplane.system_tests.driver.history_fixtures import events_page
from agentplane.testing.scripted_model import ScriptedModel

# gazelle:include_dep @pypi//protobuf


async def _create_agent(client: Client, *, environment_uid: str = "00000000-0000-4000-8000-000000000001") -> None:
    await Agent.create(
        client,
        create_autospec(SessionDispatcherClient, instance=True),
        environment=environment_service_pb2.EnvironmentDescriptor(
            name="test-environment", uid=environment_uid, identity_uid="test-identity-uid"
        ),
        harness=session_pb2.HARNESS_CODEX,
        model="test-model",
    )


def _create_error(status: int) -> httpx.HTTPStatusError:
    request = httpx.Request(
        "POST",
        "https://app.test.invalid/upstream/app/agentplane.app.AppService/CreateSession",
        headers={"Connect-Protocol-Version": "1"},
    )
    return httpx.HTTPStatusError("open refused", request=request, response=httpx.Response(status, request=request))


async def test_agent_rejects_an_empty_environment_uid_before_creating_a_session() -> None:
    client = create_autospec(Client, instance=True)
    with pytest.raises(ValueError, match="Environment UID must be nonempty"):
        await _create_agent(client, environment_uid="")
    client.create_session_and_wait.assert_not_called()


async def test_agent_create_retries_unavailable_without_creating_another_session() -> None:
    client = create_autospec(Client, instance=True)
    client.create_session_and_wait.side_effect = [_create_error(503), None]

    await _create_agent(client)

    first, retry = client.create_session_and_wait.call_args_list
    assert first == retry
    assert first.kwargs["environment_uid"] == "00000000-0000-4000-8000-000000000001"
    assert first.kwargs["identity_uid"] == "test-identity-uid"
    assert isinstance(first.args[0], UUID)
    assert first.kwargs["overrides"]["model"] == "test-model"
    assert first.kwargs["overrides"]["placement"]["environmentHosted"] == {
        "environmentUid": "00000000-0000-4000-8000-000000000001",
        "harness": "HARNESS_CODEX",
    }
    client.wait_for_session_view.assert_awaited_once_with(first.args[0], timeout_s=RUNNER_ANSWERS_SECONDS)


@pytest.mark.parametrize("status", [400, 409, 500, 502])
async def test_create_refusals_and_other_server_failures_are_not_retried(status: int) -> None:
    client = create_autospec(Client, instance=True)
    error = _create_error(status)
    client.create_session_and_wait.side_effect = error

    with pytest.raises(httpx.HTTPStatusError) as caught:
        await _create_agent(client)

    assert caught.value.response is error.response
    client.create_session_and_wait.assert_awaited_once()
    client.wait_for_session_view.assert_not_awaited()
    client.session_view.assert_not_awaited()


async def test_run_deadline_bounds_empty_history_pages(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(agent_module, "TURN_SECONDS", 0.01)
    client = create_autospec(Client, instance=True)
    dispatcher = create_autospec(SessionDispatcherClient, instance=True)
    client.read_session_events.return_value = history_service_pb2.ReadSessionEventsResponse()

    async def quiet(
        _session_id: UUID, *, after_cursor: int
    ) -> AsyncIterator[history_service_pb2.FollowSessionResponse]:
        del after_cursor
        await asyncio.Event().wait()  # History commits nothing more
        yield history_service_pb2.FollowSessionResponse()

    client.follow_session.side_effect = quiet
    with pytest.raises(TimeoutError):
        await Agent(client, dispatcher, session_id=uuid4(), cursor=0).run("test prompt")
    client.read_session_events.assert_awaited_once()
    dispatcher.submit_input.assert_awaited_once()


class _AgentHistory:
    """Append events on submission so the driver's actual read cursor determines what it sees."""

    def __init__(self, events_for: Callable[[command_pb2.Command], list[event_pb2.Event]], *, cursor: int = 0) -> None:
        expected_id = uuid4()
        events: list[event_pb2.Event] = []
        self.commands: list[command_pb2.Command] = []
        self.reads: list[int] = []

        def submit(session_id: str, command_id: str, text: str) -> session_dispatcher_pb2.Dispatch:
            assert session_id == str(expected_id)
            command = command_pb2.Command(command_id=command_id, submit_input=command_pb2.SubmitInput(text=text))
            self.commands.append(command)
            events.extend(events_for(command))
            return session_dispatcher_pb2.Dispatch(command_id=command_id, operation=command_pb2.OPERATION_SUBMIT_INPUT)

        def read(session_id: UUID, *, after_cursor: int, limit: int) -> history_service_pb2.ReadSessionEventsResponse:
            assert session_id == expected_id
            self.reads.append(after_cursor)
            offset = after_cursor - cursor
            assert 0 <= offset < len(events)
            page = events_page(after_cursor, *events[offset : offset + limit])
            page.last_cursor = cursor + len(events)
            return page

        client = create_autospec(Client, instance=True)
        client.read_session_events.side_effect = read
        dispatcher = create_autospec(SessionDispatcherClient, instance=True)
        dispatcher.submit_input.side_effect = submit
        self.agent = Agent(client, dispatcher, session_id=expected_id, cursor=cursor)


def _admitted(command: command_pb2.Command) -> event_pb2.Event:
    return event_pb2.Event(command_admitted=event_pb2.CommandAdmitted(command=command))


def _completed(turn_id: str) -> event_pb2.Event:
    return event_pb2.Event(
        turn_completed=event_pb2.TurnCompleted(turn_id=turn_id, status=event_pb2.TURN_STATUS_COMPLETED)
    )


@pytest.mark.parametrize("failure_kind", ["command_failed", "harness_launch_failed"])
async def test_run_reports_terminal_runner_failure(failure_kind: str) -> None:
    diagnostic = "test startup failed\n\x1b[31mtest detail"

    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        failure = (
            event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id=command.command_id, reason=diagnostic))
            if failure_kind == "command_failed"
            else event_pb2.Event(harness_launch_failed=event_pb2.HarnessLaunchFailed(reason=diagnostic))
        )
        return [_admitted(command), failure]

    with pytest.raises(AssertionError) as caught:
        await _AgentHistory(events).agent.run("test prompt")

    assert repr(diagnostic) in str(caught.value)
    assert "\x1b" not in str(caught.value)


async def test_run_ignores_prior_turns_and_failures_until_its_command_is_admitted() -> None:
    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        return [
            _admitted(command_pb2.Command(command_id="retained-command")),
            event_pb2.Event(
                command_failed=event_pb2.CommandFailed(command_id="retained-command", reason="old failure")
            ),
            event_pb2.Event(harness_launch_failed=event_pb2.HarnessLaunchFailed(reason="old launch failure")),
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="old", text="old answer")),
            _completed("old-turn"),
            event_pb2.Event(harness_started=event_pb2.HarnessStarted(resumed=True)),
            _admitted(command),
            event_pb2.Event(
                harness_user_message_confirmed=event_pb2.HarnessUserMessageConfirmed(
                    harness_message_id="message", origin_command_ids=[command.command_id]
                )
            ),
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="new", text="new answer")),
            _completed("new-turn"),
        ]

    history = _AgentHistory(events)
    turn = await history.agent.run("test prompt")

    assert turn.status == event_pb2.TURN_STATUS_COMPLETED
    assert turn.answer == "new answer"
    assert turn.resumed
    assert turn.input_confirmed
    assert history.reads == [0]


async def test_run_fails_on_matching_command_failure_before_admission() -> None:
    diagnostic = "command rejected before admission"

    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        return [
            event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id=command.command_id, reason=diagnostic))
        ]

    with pytest.raises(AssertionError, match=diagnostic):
        await _AgentHistory(events).agent.run("test prompt")


async def test_next_turn_re_reads_entries_after_the_returned_terminal_in_a_batched_page() -> None:
    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        if command.submit_input.text == "first prompt":
            return [
                _admitted(command),
                _completed("first"),
                _completed("later-retained"),
                event_pb2.Event(harness_started=event_pb2.HarnessStarted(resumed=True)),
            ]
        return [
            _admitted(command),
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="second", text="second answer")),
            _completed("second"),
        ]

    history = _AgentHistory(events)
    first = await history.agent.run("first prompt")
    second = await history.agent.run("second prompt")

    assert first.status == event_pb2.TURN_STATUS_COMPLETED
    assert not first.resumed
    assert second.resumed
    assert second.answer == "second answer"
    assert history.reads == [0, 2]
    assert [command.submit_input.text for command in history.commands] == ["first prompt", "second prompt"]


async def test_next_turn_reports_a_new_command_failure_without_an_awaited_id() -> None:
    client = create_autospec(Client, instance=True)
    dispatcher = create_autospec(SessionDispatcherClient, instance=True)
    diagnostic = "test notification command failed"
    client.read_session_events.return_value = events_page(
        0, event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id="incoming-command", reason=diagnostic))
    )
    with pytest.raises(AssertionError) as caught:
        await Agent(client, dispatcher, session_id=uuid4(), cursor=0).next_turn()

    assert repr(diagnostic) in str(caught.value)


async def test_credentials_turn_cancels_model_wait_when_collection_fails() -> None:
    client = create_autospec(Client, instance=True)
    dispatcher = create_autospec(SessionDispatcherClient, instance=True)
    command_id = "test-command"
    diagnostic = "test runner launch failed"
    dispatcher.submit_input.return_value = session_dispatcher_pb2.Dispatch(
        command_id=command_id, operation=command_pb2.OPERATION_SUBMIT_INPUT
    )
    request_started = asyncio.Event()
    request_cancelled = asyncio.Event()

    async def blocked_request() -> None:
        request_started.set()
        try:
            await asyncio.Event().wait()
        finally:
            request_cancelled.set()

    model = create_autospec(ScriptedModel, instance=True)
    model.request.side_effect = blocked_request

    async def history_page(
        _session_id: UUID, *, after_cursor: int, limit: int
    ) -> history_service_pb2.ReadSessionEventsResponse:
        del after_cursor, limit
        await request_started.wait()
        return events_page(
            0, event_pb2.Event(command_failed=event_pb2.CommandFailed(command_id=command_id, reason=diagnostic))
        )

    client.read_session_events.side_effect = history_page
    agent = Agent(client, dispatcher, session_id=uuid4(), cursor=0)
    async with asyncio.timeout(1):
        with pytest.raises(ExceptionGroup) as caught:
            await scripted_turn_with_admission_and_history(
                client, agent, command_id=command_id, prompt="test prompt", model=model
            )

    assert request_cancelled.is_set()
    model.reply.assert_not_awaited()
    assert isinstance(caught.value.exceptions[0], AssertionError)
    assert diagnostic in str(caught.value.exceptions[0])


@pytest.mark.parametrize(
    ("tool_succeeded", "tool_output"),
    [
        (True, 'Output:\n{"identity":{"name":"environment"}}'),
        (False, 'Exit code: 3\n{"error":{"code":"UNAVAILABLE","message":"egress rules unavailable"}}'),
    ],
)
async def test_run_preserves_tool_outcome_on_completed_turn(tool_succeeded: bool, tool_output: str) -> None:
    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        return [
            event_pb2.Event(
                native=event_pb2.Native(direction=event_pb2.DIRECTION_TO_HARNESS, line='{"test": "input"}')
            ),
            _admitted(command),
            event_pb2.Event(
                item_completed=event_pb2.ItemCompleted(
                    item_id="test-tool", tool=event_pb2.ToolResult(output=tool_output, succeeded=tool_succeeded)
                )
            ),
            event_pb2.Event(item_completed=event_pb2.ItemCompleted(item_id="test-answer", text="test answer")),
            event_pb2.Event(
                native=event_pb2.Native(direction=event_pb2.DIRECTION_FROM_HARNESS, line='{"test": "result"}')
            ),
            _completed("test-turn"),
        ]

    history = _AgentHistory(events, cursor=7)
    turn = await history.agent.run("test prompt")

    assert turn.status == event_pb2.TURN_STATUS_COMPLETED
    assert turn.tool_outputs == [tool_output]
    command = "agentplane --json egress rules"
    if tool_succeeded:
        assert turn.shell_json(command) == {"identity": {"name": "environment"}}
    else:
        with pytest.raises(AssertionError, match=r"egress rules.*failed") as caught:
            turn.shell_json(command)
        assert tool_output in str(caught.value)
        assert "[text] test answer" in str(caught.value)
    assert turn.answer == "test answer"
    assert turn.native == ['{"test": "result"}']
    assert [submitted.submit_input.text for submitted in history.commands] == ["test prompt"]


@pytest.mark.parametrize(
    "status",
    [
        event_pb2.TURN_STATUS_FAILED,
        event_pb2.TURN_STATUS_INTERRUPTED,
        event_pb2.TURN_STATUS_PROCESS_LOST,
        event_pb2.TURN_STATUS_UNSPECIFIED,
    ],
)
async def test_run_rejects_unsuccessful_terminal_after_partial_output(status: event_pb2.TurnStatus) -> None:
    diagnostic = "test upstream unavailable\n\x1b[31mtest diagnostic"

    def events(command: command_pb2.Command) -> list[event_pb2.Event]:
        if command.submit_input.text == "test admitted prompt":
            return [
                _admitted(command),
                event_pb2.Event(
                    item_completed=event_pb2.ItemCompleted(item_id="test-partial", text="test partial output")
                ),
                event_pb2.Event(text_delta=event_pb2.TextDelta(item_id="test-unfinished", text="test unfinished text")),
                event_pb2.Event(
                    turn_completed=event_pb2.TurnCompleted(turn_id="test-turn", status=status, error=diagnostic)
                ),
            ]
        return [_admitted(command), _completed("test-next-turn")]

    history = _AgentHistory(events, cursor=7)
    with pytest.raises(AssertionError) as caught:
        await history.agent.run("test admitted prompt")

    assert "test-turn" in str(caught.value)
    assert event_pb2.TurnStatus.Name(status) in str(caught.value)
    assert repr(diagnostic) in str(caught.value)
    assert "\x1b" not in str(caught.value)
    assert "test partial output" not in str(caught.value)
    (first,) = history.commands
    assert first.submit_input.text == "test admitted prompt"

    await history.agent.run("test explicit next prompt")
    _, second = history.commands
    assert second.command_id != first.command_id
    assert second.submit_input.text == "test explicit next prompt"
    assert history.reads == [7, 11]


if __name__ == "__main__":
    pytest_bazel.main()
