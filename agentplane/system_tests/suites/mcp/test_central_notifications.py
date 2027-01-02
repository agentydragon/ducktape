"""Direct Dispatcher notification tools through a restarting central Sampler."""

from __future__ import annotations

import asyncio
import json
from uuid import uuid4

import pytest
import pytest_bazel

from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.env.native.codex.testing import responses_sse
from agentplane.env.native.codex.testing.requests import ResponsesRequest
from agentplane.proto import event_pb2, session_pb2
from agentplane.system_tests.deployment.stack import StackInputs
from agentplane.system_tests.driver.central_sampler import central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session import (
    create_exact_codex_session,
    submit_exact_input,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ModelRequest, Text

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep //agentplane/system_tests/deployment:scripted_pytest_plugin
# gazelle:include_dep @pypi//protobuf
pytest_plugins = (
    "agentplane.system_tests.deployment.pytest_plugin",
    "agentplane.system_tests.deployment.scripted_pytest_plugin",
)

_NOTICE = "Agentplane inbox notice: "
_RPC_HELPER = """
async function rpcReply(name, args) {
  const result = await tools["sessions__" + name]({arguments: args});
  if (result.isError) throw new Error(JSON.stringify(result));
  return result.structuredContent;
}
async function rpc(name, args) {
  const reply = await rpcReply(name, args);
  if (reply.rpc_error) throw new Error(JSON.stringify(reply.rpc_error));
  return reply;
}
"""


def _json_object(raw: str) -> dict:
    result = json.loads(raw)
    assert isinstance(result, dict), raw
    return result


async def _cell(
    model: CodexModel, request: ModelRequest[ResponsesRequest], call_id: str, script: str
) -> tuple[ModelRequest[ResponsesRequest], str]:
    async with request._exchange as exchange:
        await exchange.send(
            *responses_sse.response_stream(
                [responses_sse.CustomToolCall(call_id, "exec", _RPC_HELPER + script)], model=request.model
            ).events
        )
    followup = await model.request()
    (output,) = [item for item in followup.tool_outputs if item.call_id == call_id]
    return followup, "\n".join(output.blocks)


async def _exec(model: CodexModel, request: ModelRequest[ResponsesRequest], call_id: str, script: str) -> dict:
    followup, raw = await _cell(model, request, call_id, script)
    await model.reply(followup, Text("Finished the notification check."))
    return _cell_output(raw)


def _cell_output(raw: str) -> dict:
    assert raw.startswith("Script completed\n"), raw
    _, separator, result = raw.partition("Output:\n")
    assert separator, raw
    return _json_object(result)


async def _wait_for_direct_mailbox(
    model: CodexModel, request: ModelRequest[ResponsesRequest], session_id: str
) -> ModelRequest[ResponsesRequest]:
    # Pod readiness does not wait for the Sampler's asynchronous RPC reflection.
    # Observe a real direct read before issuing any mutations; only retry readiness.
    script = f"""
let ready = false;
if (typeof tools.sessions__ReadMailbox === "function") {{
  try {{
    const reply = await rpc("ReadMailbox", {{session_id: {json.dumps(session_id)}}});
    ready = reply.mailbox.session_id === {json.dumps(session_id)};
  }} catch (error) {{
    if (!String(error).includes("Direct RPC is unavailable")) throw error;
  }}
}}
text(JSON.stringify({{ready}}));
"""
    try:
        async with asyncio.timeout(60):
            while True:
                request, raw = await _cell(model, request, str(uuid4()), script)
                if _cell_output(raw)["ready"]:
                    return request
                await asyncio.sleep(0.5)
    except TimeoutError as exc:
        raise AssertionError("Sampler did not discover the direct Dispatcher RPCs") from exc


def _latest_notice(request: ModelRequest[ResponsesRequest]) -> dict:
    notices = [text for text in request.user_texts if text.startswith(_NOTICE)]
    assert notices, request.user_texts
    return _json_object(notices[-1].removeprefix(_NOTICE))


@pytest.mark.scripted_model
@pytest.mark.timeout(600)
async def test_central_notification_tools_survive_service_restarts(
    cluster: Cluster, scripted: ScriptedUpstream, stack_inputs: StackInputs
) -> None:
    selected_models = stack_inputs.fixture.selected_model_ids
    assert selected_models is not None
    assert selected_models.central_sampler
    session_id, target_id, foreign_id, start_id = (str(uuid4()) for _ in range(4))
    subscription = json.dumps(
        {
            "session_id": session_id,
            "idempotency_key": "test-close-watch",
            "source": {"session": {"session_id": target_id, "events": ["SESSION_EVENT_NAME_CLOSED"]}},
        }
    )
    message = json.dumps(
        {
            "session_id": session_id,
            "message": {"idempotency_key": "test-pending-message", "body": "Pending across restart."},
        }
    )
    async with central_stack(cluster, backend=POD) as deployed, central_stack(cluster, backend=POD) as stranger:
        assert deployed.identity.uid != stranger.identity.uid
        for stack, sid in ((deployed, session_id), (deployed, target_id), (stranger, foreign_id)):
            await create_exact_codex_session(
                stack,
                sid,
                model_id=selected_models.central_sampler,
                cwd="/state/workspaces/notification-test",
                setup_script="",
            )
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)
        await submit_exact_input(deployed, session_id, command_id=start_id, text="Watch the test Session close.")
        ready = await _wait_for_direct_mailbox(model, await model.request(), session_id)
        initial = await _exec(
            model,
            ready,
            "test-create-watch",
            f"""
const message = await rpc("AppendMailboxMessage", {message});
const watch = await rpc("CreateSubscription", {subscription});
text(JSON.stringify({{message, watch}}));
""",
        )
        await wait_for_turn_status(deployed, session_id, start_id, event_pb2.TURN_STATUS_COMPLETED)
        watch = initial["watch"]["subscription"]
        sub_id = watch["subscription_id"]
        first_message = initial["message"]["entry"]
        assert first_message["message"]["sender"]["uid"] == deployed.identity.uid
        assert "sender_environment_uid" not in first_message["message"]

        # Provider acceptance can race initial notice batching. Handle a message-only notice
        # if it arrives first, and leave both entries unacknowledged across the restarts.
        for _ in range(2):
            decision_request = await model.request()
            decision_notice = _latest_notice(decision_request)
            assert decision_notice["acknowledged_at_preparation"] == 0
            decision_turn = decision_request.native.client_metadata.turn_id
            await model.reply(decision_request, Text("I will read the mailbox after restart."))
            await wait_for_turn_status(deployed, session_id, decision_turn, event_pb2.TURN_STATUS_COMPLETED)
            if decision_notice["through_at_preparation"] > int(first_message["cursor"]):
                break
        else:
            pytest.fail("The notice did not cover the subscription decision")
        decision_cursor = decision_notice["through_at_preparation"]
        for name in ("controlplane", "central-sampler"):
            deployment = f"deployment/{name}"
            await cluster.kubectl("rollout", "restart", deployment)
            await cluster.wait_for_rollout(deployment)

        # Drive a real source transition through Dispatcher, not a forged provider event.
        await deployed.dispatcher.CloseSession(
            session_dispatcher_pb2.CloseSessionRequest(session_id=target_id), timeout=15
        )
        closed_request = await model.request()
        closed_notice = _latest_notice(closed_request)
        assert closed_notice["inbox_id"] == decision_notice["inbox_id"]
        assert closed_notice["acknowledged_at_preparation"] == 0
        closed_cursor = closed_notice["through_at_preparation"]
        assert closed_cursor > decision_cursor

        ready = await _wait_for_direct_mailbox(model, closed_request, session_id)
        recovered = await _exec(
            model,
            ready,
            "test-read-and-ack-watch",
            f"""
const create = {subscription};
const session_id = create.session_id;
const ref = {{session_id, subscription_id: {json.dumps(sub_id)}}};
const replay = await rpc("CreateSubscription", create);
const listed = await rpc("ListSubscriptions", {{session_id}});
const renewed = await rpc("RenewSubscription", {{subscription: ref, version: replay.subscription.version, lifetime_days: 1}});
const read = await rpc("ReadMailbox", {{session_id}});
const ack = await rpc("AcknowledgeMailbox", {{session_id, through_cursor: "{closed_cursor}"}});
const cancelled = await rpc("CancelSubscription", ref);
const message_replay = await rpc("AppendMailboxMessage", {message});
const denied_source = await rpcReply("CreateSubscription", {{
  ...create, idempotency_key: "test-foreign-source",
  source: {{session: {{session_id: {json.dumps(foreign_id)}, events: create.source.session.events}}}},
}});
text(JSON.stringify({{replay, listed, renewed, read, ack, cancelled, message_replay, denied_source}}));
""",
        )
        await wait_for_turn_status(
            deployed, session_id, closed_request.native.client_metadata.turn_id, event_pb2.TURN_STATUS_COMPLETED
        )

        assert recovered["replay"]["subscription"]["subscription_id"] == sub_id
        assert recovered["replay"]["subscription"]["accepted"] is True
        assert [sub["subscription_id"] for sub in recovered["listed"]["subscriptions"]] == [sub_id]
        assert int(recovered["renewed"]["subscription"]["version"]) > int(watch["version"])
        assert recovered["cancelled"]["subscription"]["cancelled"] is True
        pending, decision, closed = recovered["read"]["entries"]
        assert pending == first_message == recovered["message_replay"]["entry"]
        assert int(decision["cursor"]) == decision_cursor
        assert decision["event"]["source_event_key"] == f"subscription-decision:{sub_id}"
        assert int(closed["cursor"]) == closed_cursor
        assert closed["event"]["provider"] == "sessions"
        assert closed["event"]["subscription_ids"] == [sub_id]
        assert int(recovered["ack"]["mailbox"]["acknowledged"]) == closed_cursor
        assert recovered["denied_source"]["rpc_error"]["code"] == "NOT_FOUND"

        foreign_model = scripted.session_model(foreign_id, session_pb2.HARNESS_CODEX)
        assert isinstance(foreign_model, CodexModel)
        command = str(uuid4())
        await submit_exact_input(stranger, foreign_id, command_id=command, text="Read the other Identity's inbox.")
        denied = await _exec(
            foreign_model,
            await foreign_model.request(),
            "test-foreign-inbox",
            f"""
const reply = await rpcReply("ReadMailbox", {{session_id: {json.dumps(session_id)}}});
text(JSON.stringify(reply));
""",
        )
        assert denied["rpc_error"]["code"] == "NOT_FOUND"
        await wait_for_turn_status(stranger, foreign_id, command, event_pb2.TURN_STATUS_COMPLETED)


if __name__ == "__main__":
    pytest_bazel.main()
