"""A real parent CLI delegates to both native and centrally sampled child Sessions."""

import asyncio
import json
import shlex
from pathlib import Path
from uuid import uuid4

import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, Parse

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import create_and_wait
from agentplane.env.native.codex.testing.responses_sse import CustomToolCall, FunctionCall, Message, response_stream
from agentplane.env.native.testing.model_endpoint import ModelExchange
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.history_service.testing.go_service import wait_for_history_session
from agentplane.net.peertls.config import ACTIONS_URI, HISTORY_SERVICE_URI, SESSIONS_URI
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI
from agentplane.proto import event_pb2, session_pb2
from agentplane.sampler.gateway_stack import GatewayStack
from agentplane.sampler.parent_actions_fixture import workload_actions
from agentplane.sampler.testing import Request
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE, submission
from agentplane.testing.cli_services import rpc_services_env

pytest_plugins = ("agentplane.sampler.gateway_stack",)

policy_controllers = workload_policy_controllers(HISTORY_SERVICE_URI, ACTIONS_URI, SESSIONS_URI)


@pytest.mark.parametrize("delegated", [True])
async def test_parent_cli_delegates_to_native_and_central_children(
    environment: EnvironmentCluster, gateway_stack: GatewayStack, postgres_admin_url: str, tmp_path: Path
) -> None:
    stack = gateway_stack
    async with (
        workload_actions(
            environment, stack.dispatcher_service, stack.history, postgres_admin_url, tmp_path / "actions"
        ) as actions,
        environment.policy_controller.client(POLICY_MANAGER_URI) as manager,
    ):
        instructions = "Standing child instruction: include the marker from the request."
        created_set = await manager.create_policy_set(
            "parent-actions",
            {
                "grants": [
                    {
                        "autoApprove": {
                            "exactActions": {},
                            "executionProfileId": CALLER_PROFILE,
                            "actions": {"history_wait": {"names": ["wait_for_turn"]}},
                        }
                    }
                ]
            },
        )
        await manager.create_policy_binding(
            "parent-actions",
            {
                "subject": {"identity": {"uid": environment.execution_identity.uid}},
                "policySetRefs": [{"uid": created_set.identity.uid}],
            },
        )

        async def open_native(session_id: str, *, instructions: str = "") -> None:
            await create_and_wait(
                stack.dispatcher,
                session_pb2.SessionSpec(
                    placement=session_pb2.SessionPlacement(
                        environment_hosted=session_pb2.EnvironmentHostedPlacement(
                            environment_uid=environment.uid, harness=session_pb2.HARNESS_CODEX
                        )
                    ),
                    cwd=str(tmp_path),
                    model="test-model",
                    instructions=instructions,
                ),
                environment.execution_identity,
                session_id=session_id,
            )

        parent, native, central = (str(uuid4()) for _ in range(3))
        await open_native(parent)

        expected_child: tuple[str, str, bool] | None = None

        async def respond_to_child(exchange: ModelExchange[Request]) -> None:
            assert expected_child is not None
            child_input, answer, is_central = expected_child
            model_input = json.dumps(exchange.request.body["input"])
            if is_central and "CENTRAL_CHILD_OK" in model_input:
                await exchange.send(*response_stream([Message(answer)], model="test-model").events)
                return
            assert child_input in model_input
            if is_central:
                item = CustomToolCall(
                    "child-shell",
                    "exec",
                    'const result = await tools.exec_command({cmd: "printf CENTRAL_CHILD_OK"}); text(result.output);',
                )
                await exchange.send(*response_stream([item], model="test-model").events)
            else:
                assert instructions in json.dumps(exchange.request.body)
                await exchange.send(*response_stream([Message(answer)], model="test-model").events)

        cli_environment = rpc_services_env(
            {
                "actions": (action_service_pb2.DESCRIPTOR.services_by_name["ActionService"], actions.origin),
                "sessions": (
                    session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"],
                    actions.sessions,
                ),
                "history": (history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"], actions.history),
            }
        )

        async def run_cli(*arguments: str, stdout: Path | None = None) -> str:
            command = shlex.join(
                ["env", *(f"{name}={value}" for name, value in cli_environment.items()), str(actions.cli), *arguments]
            )
            if stdout is not None:
                command += " > " + shlex.quote(str(stdout))
            command_id = str(uuid4())
            prompt = f"Run this CLI command: {command_id}"
            await stack.dispatcher.submit_input(parent, command_id, prompt)
            while True:
                async with await stack.endpoint.next() as exchange:
                    if prompt not in json.dumps(exchange.request.body["input"]):
                        await respond_to_child(exchange)
                        continue
                    await exchange.send(
                        *response_stream(
                            [FunctionCall(command_id, "exec_command", {"cmd": command, "workdir": str(tmp_path)})],
                            model="test-model",
                        ).events
                    )
                    break
            while True:
                async with await stack.endpoint.next_after_cold_tool() as exchange:
                    outputs = [
                        item["output"]
                        for item in exchange.request.body["input"]
                        if isinstance(item, dict)
                        and item.get("call_id") == command_id
                        and item["type"] == "function_call_output"
                    ]
                    if outputs:
                        (output,) = outputs
                        await exchange.send(*response_stream([Message("CLI finished.")], model="test-model").events)
                        break
                    await respond_to_child(exchange)
            assert isinstance(output, str)
            return output

        def one_json_line(output: str) -> str:
            responses = [line for line in output.splitlines() if line.startswith("{")]
            assert len(responses) == 1, output
            return responses[0]

        async def wait_for_turn(**arguments: object) -> dict:
            output = await run_cli(
                *submission("history_wait", "wait_for_turn", arguments, profile=CALLER_PROFILE, title="Wait for child")
            )
            sent = Parse(one_json_line(output), action_service_pb2.SubmitActionRequestResponse())
            assert sent.action_request.id, output
            waited = await run_cli("actions", "wait", sent.action_request.id)
            receipt = Parse(one_json_line(waited), action_service_pb2.GetActionRequestResponse()).action_request
            assert receipt.caller_identity == environment.execution_identity
            assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, receipt
            return MessageToDict(receipt.execution.result)

        async def rpc(group: str, name: str, *, error: str | None = None, **arguments: object) -> dict:
            output = await run_cli("rpc", group, name, json.dumps(arguments))
            result = json.loads(one_json_line(output))
            assert isinstance(result, dict), output
            if error:
                assert result["error"]["code"] == error, output
            else:
                assert "error" not in result, output
            return result

        # Parse stdout before the model-facing tool result can truncate the catalog.
        stdout = tmp_path / "action-catalog.json"
        tool_output = await run_cli("rpc", "actions", "ListActionGroups", "{}", stdout=stdout)
        assert stdout.is_file(), tool_output
        output = stdout.read_text()
        catalog = Parse(output, action_service_pb2.ListActionGroupsResponse())
        listed_actions = {(action.group, action.name) for group in catalog.action_groups for action in group.actions}
        for action in (
            ("sessions", "SubmitInput"),
            ("history_wait", "wait_for_turn"),
            ("environments", "ListEnvironments"),
        ):
            assert action in listed_actions, (action, output)

        def creation(session_id: str, harness: str) -> dict:
            placement = (
                {"central_sampler_v1": {"executor_environment_uid": environment.uid}}
                if harness == "HARNESS_CENTRAL_SAMPLER"
                else {"environment_hosted": {"environment_uid": environment.uid, "harness": harness}}
            )
            return {
                "identity_uid": environment.execution_identity.uid,
                "session_id": session_id,
                "spec": {
                    "placement": placement,
                    "model": "test-model",
                    "cwd": str(tmp_path / session_id),
                    "instructions": instructions,
                },
            }

        for session_id, harness in ((native, "HARNESS_CODEX"), (central, "HARNESS_CENTRAL_SAMPLER")):
            await rpc("sessions", "CreateSession", error="PERMISSION_DENIED", **creation(session_id, harness))
            for group, name in (("sessions", "GetSession"), ("history", "GetSessionSummary")):
                await rpc(group, name, error="NOT_FOUND", session_id=session_id)

        await open_native(native, instructions=instructions)
        existing = await rpc("sessions", "GetSession", session_id=native)
        assert existing["session"]["sessionId"] == native
        assert existing["session"]["identity"] == MessageToDict(environment.execution_identity)
        created_set = await manager.create_policy_set(
            "bind-child",
            {
                "grants": [
                    {
                        "session": {
                            "operations": ["OPERATION_CREATE"],
                            "targetIdentity": {"uid": environment.execution_identity.uid},
                        }
                    },
                    {
                        "environment": {
                            "operations": ["OPERATION_BIND_SESSION"],
                            "environments": [
                                {"environment": {"uid": environment.uid}, "boundIdentity": {"self": True}}
                            ],
                        }
                    },
                ]
            },
        )
        await manager.create_policy_binding(
            "bind-child",
            {
                "subject": {"identity": {"uid": environment.execution_identity.uid}},
                "policySetRefs": [{"uid": created_set.identity.uid}],
            },
        )
        await manager.wait_for_binding("bind-child", "EnvironmentReady", timeout_s=15, poll_s=0.1)
        created = await rpc("sessions", "CreateSession", **creation(central, "HARNESS_CENTRAL_SAMPLER"))
        assert created["session"]["identity"] == MessageToDict(environment.execution_identity)
        retained = await stack.dispatcher.get_session(central)
        assert retained.placement.central_sampler_v1.executor_environment_uid == environment.uid

        async def list_turns(child: str) -> history_service_pb2.ListSessionTurnsResponse:
            listed = await rpc("history", "ListSessionTurns", session_id=child, limit=10)
            return Parse(json.dumps(listed), history_service_pb2.ListSessionTurnsResponse())

        for child in (native, central):
            expected: list[str] = []
            inputs: list[tuple[str, str]] = []
            # Dispatcher creation can return before History records the child, which History's reads
            # do not find until then.
            async with asyncio.timeout(15):
                await wait_for_history_session(stack.history.reader, child)
            listed = await list_turns(child)
            assert not listed.turns
            for _ in range(2 if child == native else 1):
                child_input = f"Return child marker {uuid4()}."
                answer = f"Child answer {uuid4()}."
                command_id = str(uuid4())

                expected_child = (child_input, answer, child == central)
                child_submission = await rpc(
                    "sessions", "SubmitInput", session_id=child, command_id=command_id, text=child_input
                )
                assert child_submission["dispatch"]["sessionId"] == child
                waited = await wait_for_turn(session_id=child, after_cursor=str(listed.through_cursor), wait_seconds=30)
                assert waited["completed"]
                assert waited["turn"]["status"] == "TURN_STATUS_COMPLETED"
                expected_child = None
                dispatch = await rpc("sessions", "GetDispatch", command_id=command_id)
                assert dispatch["dispatch"]["sessionId"] == child
                summary = await rpc("history", "GetSessionSummary", session_id=child)
                assert summary["summary"]["sessionId"] == child
                expected.append(answer)
                inputs.append((child_input, command_id))
                listed = await list_turns(child)
                turns = list(reversed(listed.turns))
                assert turns[-1].turn_id == waited["turn"]["turn_id"]
                assert [turn.status for turn in turns] == [event_pb2.TURN_STATUS_COMPLETED] * len(expected)
                # The CLI's output reaches the test through the parent's exec_command output, which
                # Codex truncates, so the read leaves out the bulky kinds (boundary records, deltas).
                read = await rpc(
                    "history",
                    "ReadSessionEvents",
                    session_id=child,
                    turns={"turn_ids": [turn.turn_id for turn in turns]},
                    kinds=TURN_SUMMARY_KINDS,
                    limit=1000,
                )
                page = Parse(json.dumps(read), history_service_pb2.ReadSessionEventsResponse())
                assert len(page.entries) < 1000
                assert (turn_answers(page), confirmed_inputs(page)) == (expected, inputs)
                if child == central:
                    assert any(
                        entry.event.HasField("item_started")
                        and entry.event.item_started.kind == event_pb2.ITEM_KIND_TOOL_CALL
                        for entry in page.entries
                    )


TURN_SUMMARY_KINDS = [
    "EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED",
    "EVENT_KIND_TURN_STARTED",
    "EVENT_KIND_ITEM_STARTED",
    "EVENT_KIND_ITEM_COMPLETED",
    "EVENT_KIND_TURN_COMPLETED",
]


def turn_answers(page: history_service_pb2.ReadSessionEventsResponse) -> list[str]:
    """Each read turn's last assistant text, in turn order."""
    assistant_items: set[str] = set()
    answers: list[str] = []
    for entry in page.entries:
        match entry.event.WhichOneof("observation"):
            case "turn_started":
                answers.append("")
            case "item_started" if entry.event.item_started.kind == event_pb2.ITEM_KIND_ASSISTANT_TEXT:
                assistant_items.add(entry.event.item_started.item_id)
            case "item_completed" if entry.event.item_completed.item_id in assistant_items:
                answers[-1] = entry.event.item_completed.text
    return answers


def confirmed_inputs(page: history_service_pb2.ReadSessionEventsResponse) -> list[tuple[str, str]]:
    """The inputs the harness confirmed, once each: a harness can confirm one message again."""
    inputs: dict[str, tuple[str, str]] = {}
    for entry in page.entries:
        if entry.event.HasField("harness_user_message_confirmed"):
            confirmed = entry.event.harness_user_message_confirmed
            (command_id,) = confirmed.origin_command_ids
            key = confirmed.harness_message_id or str(entry.cursor)
            value = (confirmed.text, command_id)
            previous = inputs.setdefault(key, value)
            assert previous == value
    return list(inputs.values())


if __name__ == "__main__":
    pytest_bazel.main()

# Generated protobuf stubs require their direct typing dependency.
# gazelle:include_dep @pypi//protobuf
