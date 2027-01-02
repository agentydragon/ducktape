"""Drive another Identity's Session through direct CLI calls. Verify Action replay with a history wait."""

import asyncio
import json
import shlex
from uuid import UUID, uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE, CLI, assert_retired_submission, json_command
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, TURN_SECONDS, WORKING_DIRECTORY
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER, Environments
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.policy_objects import POLICY_SYNC_SECONDS, PolicyObjects
from agentplane.system_tests.driver.scripted_agent import ScriptedAgent, play_cli_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.retry import exception_attempts
from agentplane.testing.scripted_model import ShellCall, Text


async def an_identity_drives_a_session_it_was_granted(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    environments: Environments,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
    policy_objects: PolicyObjects,
    environment_prefix: str,
) -> None:
    """Create, drive and read a worker's Session under a grant, then lose access when the grant is deleted."""
    delegator_view = await environments(f"{environment_prefix}-delegator-{harness}")
    worker_view = await environments(f"{environment_prefix}-worker-{harness}")
    worker = await environment_identity(cluster, worker_view)
    grant = f"{environment_prefix}-{uuid4().hex[:8]}"
    set_uid = await policy_objects.create_set(
        grant,
        [
            {
                "session": {
                    "operations": ["OPERATION_READ", "OPERATION_CONTROL", "OPERATION_CREATE"],
                    "targetIdentity": {"uid": worker.uid},
                }
            },
            {
                "environment": {
                    "operations": ["OPERATION_BIND_SESSION", "OPERATION_READ"],
                    "environments": [{"environment": {"uid": worker_view.uid}, "boundIdentity": {"uid": worker.uid}}],
                }
            },
        ],
    )
    await policy_objects.create_binding(grant, environment=delegator_view, policy_set_uids=[set_uid])
    await policy_objects.wait_ready(grant, "EnvironmentReady")
    delegator = await ScriptedAgent.create(
        client, dispatcher, delegator_view, harness=harness, model=offered_model, upstream=scripted
    )
    # Resolve the execution Identity as the delegator, just as a real caller must do.
    descriptor = json.loads(
        await cluster.exec(
            delegator_view.kubernetes_diagnostics.pod.name,
            CLI,
            "environments",
            "get",
            "--uid",
            worker_view.uid,
            container=ENVIRONMENT_RUNTIME_CONTAINER,
        )
    )
    execution_uid = descriptor["identity_uid"]
    assert execution_uid == worker.uid

    await assert_retired_submission(cluster, delegator_view, "policy", "ListPolicySetNames", {})
    delegator_identity = await environment_identity(cluster, delegator_view)
    await assert_retired_submission(
        cluster,
        delegator_view,
        "policy",
        "GrantIdentityPolicyBinding",
        {"identity_uid": delegator_identity.uid, "policy_sets": [grant]},
    )

    session_id = str(uuid4())
    session = {"session_id": session_id}
    spec = {
        "placement": {
            "environment_hosted": {"harness": session_pb2.Harness.Name(harness), "environment_uid": worker_view.uid}
        },
        "model": offered_model,
        "cwd": WORKING_DIRECTORY,
        "reasoning_effort": "low",
    }
    opened = await delegator.rpc("sessions", "CreateSession", {**session, "spec": spec, "identity_uid": execution_uid})
    assert opened["session"]["sessionId"] == session_id, opened
    await client.wait_for_session_view(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
    command_id = str(uuid4())
    sent = await delegator.rpc(
        "sessions", "SubmitInput", {**session, "command_id": command_id, "text": "Run the test command."}
    )
    assert sent["dispatch"]["sessionId"] == session_id, sent

    # The worker can read its own Session.
    own = json.loads(
        await play_cli_turn(
            scripted.model(worker_view.uid, harness),
            "rpc",
            "history",
            "ListSessionTurns",
            json.dumps({**session, "limit": 1}),
        )
    )
    assert "error" not in own, own
    async for attempt in exception_attempts(timeout=TURN_SECONDS, interval=1):
        with attempt:
            session_view = await client.wait_for_session_view(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
            assert session_view.last_turn_status == "TURN_STATUS_COMPLETED", session_view

    # A Session activity change alone cannot identify the turn that processed this command.
    confirmed = await delegator.rpc(
        "history", "ReadSessionEvents", {**session, "commands": {"command_ids": [command_id]}, "limit": 100}
    )
    turn_ids = {
        message["turnId"]
        for entry in confirmed["entries"]
        if (message := entry["event"].get("harnessUserMessageConfirmed")) and command_id in message["originCommandIds"]
    }
    listed = await delegator.rpc("history", "ListSessionTurns", {**session, "limit": 1})
    (turn,) = listed["turns"]
    assert turn_ids == {turn["turnId"]}
    assert turn["status"] == "TURN_STATUS_COMPLETED"
    dispatch = (await delegator.rpc("sessions", "GetDispatch", {"command_id": command_id}))["dispatch"]
    assert dispatch["sessionId"] == session_id
    assert dispatch["state"] == "DELIVERY_STATE_RUNNER_ADMITTED"

    waited = await delegator.submit(
        "history_wait",
        "wait_for_turn",
        {**session, "after_cursor": "0", "wait_seconds": 5},
        profile=CALLER_PROFILE,
        title="Wait for test turn",
        wait=True,
    )
    assert waited.state == action_service_pb2.ACTION_STATE_SUCCEEDED, waited
    await _verify_action_replay(delegator, str(waited.id))

    await policy_objects.delete_binding(grant)
    # Wait for the History policy reader to observe the withdrawal.
    async for attempt in exception_attempts(timeout=POLICY_SYNC_SECONDS, interval=1):
        with attempt:
            revoked = await delegator.rpc("history", "GetSessionSummary", session)
            assert revoked.get("error", {}).get("code") == "NOT_FOUND", revoked


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf


async def _verify_action_replay(agent: ScriptedAgent, request_id: str) -> None:
    """Subscribe after completion and answer the model request that sees the replay notice."""
    session = str(agent.agent.session_id)
    body = json.dumps(
        {
            "sessionId": session,
            "idempotencyKey": f"replay-{request_id}",
            "source": {"actions": {"requestId": request_id, "afterSequence": 0}},
        }
    )
    create = json_command("notifications", "subscribe", "create", "--request-file", "-")
    subscribe = f"printf %s {shlex.quote(body)} | {create}"
    async with asyncio.TaskGroup() as turns:
        turns.create_task(agent.agent.run("Check delivery of the completed Action."))
        request = await agent.model.request()

        async def command(cmd: str) -> str:
            nonlocal request
            call = ShellCall(call_id=f"call-{uuid4().hex[:8]}", command=cmd)
            await agent.model.reply(request, call)
            request = await agent.model.request()
            output = one(o for o in request.tool_outputs if o.call_id == call.call_id)
            return one(line for block in output.blocks for line in block.splitlines() if line.startswith("{"))

        subscription = json_format.Parse(await command(subscribe), session_dispatcher_pb2.MailboxSubscription())
        async for attempt in exception_attempts(timeout=30, interval=1):
            with attempt:
                raw = await command(
                    json_command("rpc", "sessions", "ReadMailbox", json.dumps({"sessionId": session, "limit": 100}))
                )
                inbox = json_format.Parse(raw, session_dispatcher_pb2.ReadMailboxResponse())
                replay = [
                    entry
                    for entry in inbox.entries
                    if entry.event.provider == "actions" and entry.event.source_event_key.startswith(f"{request_id}:")
                ]
                assert replay, "no replayed Action events"
                terminal = replay[-1]
                action_event = json_format.Parse(terminal.event.payload, action_service_pb2.ActionEvent())
                assert action_event.state == action_service_pb2.ACTION_STATE_SUCCEEDED, action_event

                # Acknowledgement doesn't withdraw an inbox notice already queued for the harness.
                # Keep driving model requests until one actually includes the notice for this cursor.
                prefix = "Agentplane inbox notice: "
                notices = [
                    json.loads(text.removeprefix(prefix)) for text in request.user_texts if text.startswith(prefix)
                ]
                assert any(
                    notice["inbox_id"] == inbox.mailbox.mailbox_id
                    and notice["through_at_preparation"] >= terminal.cursor
                    for notice in notices
                ), "the model has not received the terminal replay notice"

        assert list(terminal.event.subscription_ids) == [subscription.subscription_id]
        acknowledged = await command(
            json_command(
                "rpc",
                "sessions",
                "AcknowledgeMailbox",
                json.dumps({"sessionId": session, "throughCursor": str(terminal.cursor)}),
            )
        )
        receipt = json_format.Parse(acknowledged, session_dispatcher_pb2.AcknowledgeMailboxResponse())
        assert receipt.mailbox.acknowledged == terminal.cursor
        await agent.model.reply(request, Text("Read and acknowledged."))
