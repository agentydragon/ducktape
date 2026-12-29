"""Real central sampling through Gateway, Runner, exec-server and authenticated History."""

import asyncio
import base64
import io
import json
import os
import shlex
from pathlib import Path
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, Parse
from PIL import Image

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import admitted, create_and_wait
from agentplane.env.api import executor_pb2, executor_pb2_grpc
from agentplane.env.native.codex.testing.requests import InputMessage, ResponsesRequest
from agentplane.env.native.codex.testing.responses_sse import (
    CustomToolCall,
    FunctionCall,
    Message,
    Reasoning,
    response_stream,
)
from agentplane.env.native.testing.model_endpoint import ModelExchange
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion, inspect_executor_companion
from agentplane.grpc.calls import dial
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.history_service.testing.go_service import wait_for_history_session
from agentplane.net.peertls.config import ACTIONS_URI, CENTRAL_SAMPLER_URI, HISTORY_SERVICE_URI
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.sampler.api import sampler_admin_pb2, sampler_pb2
from agentplane.sampler.gateway_stack import GatewayStack, assert_history_ready, capture_sampler_failure
from agentplane.sampler.parent_actions_fixture import workload_actions
from agentplane.sampler.testing import Request, create_request, turn_completed, wait_for_command
from agentplane.system_tests.driver.action_cli import submission

pytest_plugins = ("agentplane.sampler.gateway_stack",)

policy_controllers = workload_policy_controllers(HISTORY_SERVICE_URI, ACTIONS_URI)


def _stale_scope(destination, expected_incarnation_uid: str, session_id: str) -> executor_pb2.ExecutionScope:
    scope = executor_pb2.ExecutionScope(destination=destination, expected_incarnation_uid=expected_incarnation_uid)
    scope.session_id = session_id
    return scope


async def test_gateway_shell_patch_and_history_survive_executor_loss(
    environment: EnvironmentCluster, gateway_stack: GatewayStack, executor_companion: ExecutorCompanion, tmp_path: Path
) -> None:
    request = create_request(tmp_path / "workspace")
    request.spec.placement.central_sampler_v1.executor_environment_uid = environment.uid
    request.setup_script = (
        "printf before > artifact.txt\nprintf 'gateway setup stdout\\n'\nprintf 'gateway setup stderr\\n' >&2\n"
    )
    session_id = request.session_id
    stack = gateway_stack
    async with capture_sampler_failure(stack.store, session_id):
        stub, endpoint, dispatcher = stack.sampler, stack.endpoint, stack.dispatcher
        environments, remote, running_runner = stack.environments, stack.remote, stack.runner
        history, store = stack.history, stack.store
        initial_companion = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
        recovery = sampler_admin_pb2.RecoverSessionRequest(
            session_id=session_id, operator_note="Check missing session."
        )
        with pytest.raises(grpc.aio.AioRpcError) as bearer_rejected:
            await stub.admin.RecoverSession(recovery, metadata=(("authorization", "Bearer ignored"),), timeout=10)
        assert bearer_rejected.value.code() == grpc.StatusCode.UNAUTHENTICATED
        assert not await store.events(session_id, 0, limit=1000)
        with pytest.raises(grpc.aio.AioRpcError) as absent_session:
            await stub.admin.RecoverSession(recovery, timeout=10)
        assert absent_session.value.code() == grpc.StatusCode.NOT_FOUND
        await create_and_wait(
            dispatcher,
            request.spec,
            environment.execution_identity,
            session_id=session_id,
            setup_script=request.setup_script,
        )
        shell = await dispatcher.submit_input(session_id, "shell-and-patch", "Write, patch and read the file.")
        await admitted(dispatcher, shell)
        code = (
            "text(await tools.apply_patch("
            + json.dumps("*** Begin Patch\n*** Update File: artifact.txt\n@@\n-before\n+after\n*** End Patch")
            + '));\ntext(await tools.exec_command({cmd:"cat artifact.txt"}));'
            # The cell reports on the image instead of emitting it: the scripted
            # provider accepts at most 1 MiB request bodies.
            + '\nconst viewed = await tools.view_image({path:"noise.png"});'
            + "\ntext(viewed.image_url.length);\ntext(viewed.image_url.slice(-64));"
        )
        # Incompressible pixels keep the file above the relay's 1 MiB message bound.
        noise = io.BytesIO()
        Image.frombytes("RGB", (640, 640), os.urandom(640 * 640 * 3)).save(noise, format="PNG")
        assert noise.tell() > 1024 * 1024
        noise_url = "data:application/octet-stream;base64," + base64.b64encode(noise.getvalue()).decode()
        reasoning = "I will patch the artifact prepared by the setup script."
        answer = "Patched artifact: after"
        async with await endpoint.next() as exchange:
            assert (tmp_path / "workspace" / "artifact.txt").read_text() == "before"
            (tmp_path / "workspace" / "noise.png").write_bytes(noise.getvalue())
            await exchange.send(
                *response_stream(
                    [Reasoning(reasoning, "opaque-shell-patch-reasoning"), CustomToolCall("shell-patch", "exec", code)],
                    model="test-model",
                ).events
            )
        async with await endpoint.next_after_cold_tool() as exchange:
            outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            assert "after" in json.dumps(outputs)
            assert (tmp_path / "workspace" / "artifact.txt").read_text() == "after\n"
            assert [part["text"] for part in outputs[-1]["output"][-2:]] == [str(len(noise_url)), noise_url[-64:]]
            await exchange.send(*response_stream([Message(answer)], model="test-model").events)
        assert (
            await turn_completed(stub, session_id, "shell-and-patch", timeout_s=20)
        ).status == event_pb2.TURN_STATUS_COMPLETED
        async with dial(
            environments.runtime_target, channel_credentials=environments.channel_credentials(CENTRAL_SAMPLER_URI)
        ) as gateway_channel:
            stale_stream = executor_pb2_grpc.ExecutorStub(gateway_channel).OpenSession(
                executor_pb2.OpenSessionRequest(
                    scope=_stale_scope(environment.destination, "stale-" + environment.pod_uid, session_id),
                    request_id=str(uuid4()),
                )
            )
            with pytest.raises(grpc.aio.AioRpcError) as rejected:
                await stale_stream.read()
            assert rejected.value.code() == grpc.StatusCode.FAILED_PRECONDITION

        outage_command_id = str(uuid4())
        outage_prompt = "Complete this input while History is unavailable."
        dispatch = await dispatcher.submit_input(session_id, outage_command_id, outage_prompt)
        assert dispatch.command_id == outage_command_id
        assert (await admitted(dispatcher, dispatch)).environment_uid == environment.uid
        outage_request = await endpoint.next()
        parsed = ResponsesRequest.model_validate(outage_request.request.body)
        assert parsed.client_metadata.session_id == session_id
        assert any(isinstance(item, InputMessage) and item.text == outage_prompt for item in parsed.input)
        active = await store.get_session(session_id)
        assert active.active_turn_id == outage_command_id
        before = await history.folded(UUID(session_id), active.cursor)
        assert before.attached.active_turn_id == outage_command_id
        prefix = list((await history.reader.read_session_events(session_id, limit=before.committed_cursor)).entries)
        assert prefix[-1].cursor == before.committed_cursor

        async def finish_with_history_stopped() -> None:
            assert history.process.process.returncode == 0
            async with history.reader.new_client() as outage_reader:
                outage_reader.request_timeout_s = 0.5
                with pytest.raises(TimeoutError):
                    await outage_reader.get_session_summary(session_id)
            await remote.list_sessions(environment.destination)
            async with outage_request as exchange:
                await exchange.send(
                    *response_stream(
                        [Message("This turn completed while History was unavailable.")], model="test-model"
                    ).events
                )
            assert (
                await turn_completed(stub, session_id, outage_command_id, timeout_s=20)
            ).status == event_pb2.TURN_STATUS_COMPLETED

            outage_suffix.extend(await store.events(session_id, before.committed_cursor, limit=1000))
            assert outage_suffix[-1].cursor == (await store.get_session(session_id)).cursor

        outage_suffix: list[event_log_pb2.EventEntry] = []
        await history.restart(while_stopped=finish_with_history_stopped)
        await history.reader.redial()
        (terminal,) = [
            entry
            for entry in outage_suffix
            if entry.event.HasField("turn_completed") and entry.event.turn_completed.turn_id == outage_command_id
        ]
        assert terminal.cursor > before.committed_cursor
        outage_cursor = outage_suffix[-1].cursor
        await assert_history_ready(history, session_id, outage_cursor)
        backfilled = await history.reader.read_session_events(
            session_id, after_cursor=before.committed_cursor, limit=len(outage_suffix)
        )
        assert list(backfilled.entries) == outage_suffix

        next_command_id = str(uuid4())
        next_prompt = "Complete a fresh input after History recovery."
        dispatch = await dispatcher.submit_input(session_id, next_command_id, next_prompt)
        assert dispatch.command_id == next_command_id
        assert (await admitted(dispatcher, dispatch)).environment_uid == environment.uid
        async with await endpoint.next() as exchange:
            parsed = ResponsesRequest.model_validate(exchange.request.body)
            assert parsed.client_metadata.session_id == session_id
            assert any(isinstance(item, InputMessage) and item.text == next_prompt for item in parsed.input)
            await exchange.send(
                *response_stream(
                    [Message("The fresh input completed after History recovery.")], model="test-model"
                ).events
            )
        assert (
            await turn_completed(stub, session_id, next_command_id, timeout_s=20)
        ).status == event_pb2.TURN_STATUS_COMPLETED
        for command_id in (outage_command_id, next_command_id):
            await wait_for_command(store, session_id, command_id, sampler_pb2.COMMAND_OUTCOME_APPLIED)
        recovered_snapshot = await store.get_session(session_id)
        await assert_history_ready(history, session_id, recovered_snapshot.cursor)
        final_page = await history.reader.read_session_events(session_id, limit=1000)
        final_history = list(final_page.entries)
        assert final_history == await store.events(session_id, 0, limit=1000)
        assert final_history[: len(prefix) + len(outage_suffix)] == [*prefix, *outage_suffix]
        assert [entry.cursor for entry in final_history] == list(
            range(final_history[0].cursor, final_history[0].cursor + len(final_history))
        )
        command_ids = {outage_command_id, next_command_id}
        settled = [
            command_id
            for entry in final_history
            if entry.event.HasField("harness_user_message_confirmed")
            for command_id in entry.event.harness_user_message_confirmed.origin_command_ids
            if command_id in command_ids
        ]
        assert settled == [outage_command_id, next_command_id]
        assert not any(
            entry.event.command_failed.command_id in command_ids or entry.event.command_noop.command_id in command_ids
            for entry in final_history
        )
        shutdown = asyncio.create_task(running_runner.stop())
        try:
            await shutdown
            # Orderly lease release fences the owned process domain and leaves the
            # companion healthy in a fresh idle generation before Runner exits.
            companion_status = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
            assert companion_status.generation != initial_companion.generation
            assert not companion_status.owned
            await asyncio.to_thread(executor_companion.check_health)
        finally:
            if not shutdown.done():
                shutdown.cancel()
                await asyncio.gather(shutdown, return_exceptions=True)
        session = await store.get_session(session_id)
        await history.folded(UUID(session_id), session.cursor)
        original = await store.events(session_id, 0, limit=1000)
        page = await history.reader.read_session_events(session_id, limit=1000)
        assert list(page.entries) == original
        setup_events = [entry.event for entry in page.entries]
        assert sum(event.HasField("setup_started") for event in setup_events) == 1
        assert [event.setup_finished.exit_code for event in setup_events if event.HasField("setup_finished")] == [0]
        assert (
            b"".join(event.setup_output.stdout for event in setup_events if event.HasField("setup_output"))
            == b"gateway setup stdout\n"
        )
        assert (
            b"".join(event.setup_output.stderr for event in setup_events if event.HasField("setup_output"))
            == b"gateway setup stderr\n"
        )
        (shell_terminal,) = [
            entry
            for entry in page.entries
            if entry.event.HasField("turn_completed") and entry.event.turn_completed.turn_id == shell.command_id
        ]
        completed = [entry for entry in page.entries if entry.event.HasField("item_completed")]
        for text in (reasoning, answer):
            (item,) = [entry for entry in completed if entry.event.item_completed.text == text]
            assert item.event.source_sequences
            assert item.origin.source_id == shell_terminal.origin.source_id
            for sequence in item.event.source_sequences:
                source = next(entry for entry in page.entries if entry.origin.sequence == sequence)
                assert source.event.HasField("boundary_record")
        assert any(
            entry.event.item_completed.tool.succeeded and "after" in entry.event.item_completed.tool.output
            for entry in completed
        )
        entities = await history.reader.read_session_view_entities(
            history_service_pb2.ReadSessionViewEntitiesRequest(
                session_id=session_id, range=history_service_pb2.EntityRange(limit=200)
            )
        )
        assert all(entity.session_id == session_id for entity in entities.entities)
        for text in (reasoning, answer):
            (item,) = [entry for entry in completed if entry.event.item_completed.text == text]
            (entity,) = [
                entity
                for entity in entities.entities
                if entity.HasField("item") and entity.entity_id == item.event.item_completed.item_id
            ]
            assert entity.item.HasField("text")
            assert entity.item.HasField("text_ref")
        for kind in (event_pb2.ITEM_KIND_REASONING, event_pb2.ITEM_KIND_ASSISTANT_TEXT, event_pb2.ITEM_KIND_TOOL_CALL):
            assert any(entity.HasField("item") and entity.item.kind == kind for entity in entities.entities)
        assert any(
            entity.HasField("confirmed_input") and shell.command_id in entity.confirmed_input.origin_command_ids
            for entity in entities.entities
        )
        summary = await history.reader.get_session_summary(session_id)
        assert summary.environment_uid == environment.uid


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
        await manager.create_policy_set(
            "parent-actions",
            {
                "grants": [
                    {
                        "autoApprove": {
                            "exactActions": {},
                            "actionsV2": {
                                "sessions": {"names": ["create", "submit_input", "get_session", "get_dispatch"]},
                                "history": {
                                    "names": [
                                        "get_session_summary",
                                        "wait_for_turn",
                                        "list_session_turns",
                                        "read_session_events",
                                    ]
                                },
                            },
                        }
                    }
                ]
            },
        )
        await manager.create_policy_binding(
            "parent-actions",
            {
                "subject": {"identity": {"name": environment.execution_identity_name}},
                "policySetRefs": [{"name": "parent-actions"}],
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

        async def run_cli(*arguments: str) -> str:
            command = shlex.join(["env", f"AGENTPLANE_ACTIONS_URL={actions.origin}", str(actions.cli), *arguments])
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

        async def submit(
            group: str, name: str, arguments: dict, *, state: action_service_pb2.ActionState
        ) -> action_service_pb2.ActionRequest:
            output = await run_cli(
                "--json", *submission(group, name, arguments, title="Delegate through CLI", wait=True)
            )
            receipts = [line for line in output.splitlines() if line.startswith("{") and '"id"' in line]
            assert len(receipts) == 1, output
            receipt = Parse(receipts[0], action_service_pb2.ActionRequest())
            assert (receipt.action.group, receipt.action.name) == (group, name)
            assert receipt.caller_identity == environment.execution_identity
            assert receipt.state == state, receipt
            return receipt

        async def succeeded(group: str, name: str, **arguments: object) -> dict:
            return MessageToDict(
                (await submit(group, name, arguments, state=action_service_pb2.ACTION_STATE_SUCCEEDED)).execution.result
            )

        for group, expected_action in (
            ("sessions", "submit_input"),
            ("history", "wait_for_turn"),
            ("environments", "list"),
        ):
            assert f"{group}/{expected_action}" in await run_cli("actions", "list", group)

        def creation(session_id: str, harness: str) -> dict:
            placement = (
                {"central_sampler_v1": {"executor_environment_uid": environment.uid}}
                if harness == "HARNESS_CENTRAL_SAMPLER"
                else {"environment_hosted": {"environment_uid": environment.uid, "harness": harness}}
            )
            return {
                "identity": {"uid": environment.execution_identity.uid},
                "session_id": session_id,
                "spec": {
                    "placement": placement,
                    "model": "test-model",
                    "cwd": str(tmp_path / session_id),
                    "instructions": instructions,
                },
            }

        for session_id, harness in ((native, "HARNESS_CODEX"), (central, "HARNESS_CENTRAL_SAMPLER")):
            denied = await succeeded("sessions", "create", **creation(session_id, harness))
            assert denied["rpc_error"]["code"] == "PERMISSION_DENIED"
            for group, name in (("sessions", "get_session"), ("history", "get_session_summary")):
                absent = await succeeded(group, name, session_id=session_id)
                assert absent["rpc_error"]["code"] == "NOT_FOUND"

        await open_native(native, instructions=instructions)
        existing = await succeeded("sessions", "get_session", session_id=native)
        assert existing["session"]["session_id"] == native
        assert existing["session"]["identity"] == MessageToDict(environment.execution_identity)
        await manager.create_policy_set(
            "bind-child",
            {
                "grants": [
                    {
                        "session": {
                            "operations": ["OPERATION_CREATE"],
                            "targetIdentity": MessageToDict(environment.execution_identity),
                        }
                    },
                    {
                        "environment": {
                            "operations": ["OPERATION_BIND_SESSION"],
                            "environments": [
                                {
                                    "sandbox": {"name": environment.name, "uid": environment.uid},
                                    "boundIdentity": {"self": True},
                                }
                            ],
                        }
                    },
                ]
            },
        )
        await manager.create_policy_binding(
            "bind-child",
            {
                "subject": {"identity": {"name": environment.execution_identity_name}},
                "policySetRefs": [{"name": "bind-child"}],
            },
        )
        await manager.wait_for_binding("bind-child", "EnvironmentReady", timeout_s=15, poll_s=0.1)
        created = await succeeded("sessions", "create", **creation(central, "HARNESS_CENTRAL_SAMPLER"))
        assert created["session"]["identity"] == MessageToDict(environment.execution_identity)
        retained = await stack.dispatcher.get_session(central)
        assert retained.placement.central_sampler_v1.executor_environment_uid == environment.uid

        async def list_turns(child: str) -> history_service_pb2.ListSessionTurnsResponse:
            listed = await succeeded("history", "list_session_turns", session_id=child, limit=10)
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
                child_submission = await succeeded(
                    "sessions", "submit_input", session_id=child, command_id=command_id, text=child_input
                )
                assert child_submission["dispatch"]["session_id"] == child
                waited = await succeeded(
                    "history",
                    "wait_for_turn",
                    session_id=child,
                    after_cursor=str(listed.through_cursor),
                    wait_seconds=30,
                )
                assert waited["completed"]
                assert waited["turn"]["status"] == "TURN_STATUS_COMPLETED"
                expected_child = None
                dispatch = await succeeded("sessions", "get_dispatch", command_id=command_id)
                assert dispatch["dispatch"]["session_id"] == child
                summary = await succeeded("history", "get_session_summary", session_id=child)
                assert summary["summary"]["session_id"] == child
                expected.append(answer)
                inputs.append((child_input, command_id))
                listed = await list_turns(child)
                turns = list(reversed(listed.turns))
                assert turns[-1].turn_id == waited["turn"]["turn_id"]
                assert [turn.status for turn in turns] == [event_pb2.TURN_STATUS_COMPLETED] * len(expected)
                # The CLI's output reaches the test through the parent's exec_command output, which
                # Codex truncates, so the read leaves out the bulky kinds (boundary records, deltas).
                read = await succeeded(
                    "history",
                    "read_session_events",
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
