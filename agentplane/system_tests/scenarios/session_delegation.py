"""Drive another Identity's Session through direct CLI calls. Verify Action replay with a history wait."""

import asyncio
import json
from uuid import UUID, uuid4

from google.protobuf import json_format

from agentplane.action_service.api import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE, CLI, assert_retired_submission
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, TURN_SECONDS, WORKING_DIRECTORY
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER, Environments
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.policy_objects import POLICY_SYNC_SECONDS, PolicyObjects
from agentplane.system_tests.driver.scripted_agent import ScriptedAgent, play_cli_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.retry import exception_attempts
from agentplane.testing.scripted_model import Text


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
            "rpc",
            "environments",
            "GetEnvironment",
            json.dumps({"environmentUid": worker_view.uid}),
            container=ENVIRONMENT_RUNTIME_CONTAINER,
        )
    )
    execution_uid = descriptor["environment"]["identityUid"]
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
    )
    assert waited.state == action_service_pb2.ACTION_STATE_SUCCEEDED, waited
    await _verify_action_replay(cluster, delegator_view.kubernetes_diagnostics.pod.name, delegator, str(waited.id))

    await policy_objects.delete_binding(grant)
    # Wait for the History policy reader to observe the withdrawal.
    async for attempt in exception_attempts(timeout=POLICY_SYNC_SECONDS, interval=1):
        with attempt:
            revoked = await delegator.rpc("history", "GetSessionSummary", session)
            assert revoked.get("error", {}).get("code") == "NOT_FOUND", revoked


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf


async def _verify_action_replay(cluster: Cluster, pod: str, agent: ScriptedAgent, request_id: str) -> None:
    """Replay a completed Action and let the platform notice drive the idle Session."""
    session = str(agent.agent.session_id)
    # Create the watch as the same Environment Identity, without a user turn
    # that can race the inbox delivery and leave a model exchange unanswered.
    raw = await cluster.kubectl(
        "exec",
        "-i",
        pod,
        "-c",
        ENVIRONMENT_RUNTIME_CONTAINER,
        "--",
        CLI,
        "rpc",
        "sessions",
        "CreateSubscription",
        "-",
        body={
            "sessionId": session,
            "idempotencyKey": f"replay-{request_id}",
            "source": {"actions": {"requestId": request_id}},
        },
    )
    subscription = json_format.Parse(raw, session_dispatcher_pb2.CreateSubscriptionResponse()).subscription

    async def mailbox(method: str, arguments: dict[str, object]) -> str:
        return await cluster.exec(
            pod,
            CLI,
            "rpc",
            "sessions",
            method,
            json.dumps({"sessionId": session, **arguments}),
            container=ENVIRONMENT_RUNTIME_CONTAINER,
        )

    async with asyncio.timeout(TURN_SECONDS):
        while True:
            request = await agent.model.request()
            await agent.model.reply(request, Text("Read the replay notice."))
            await agent.agent.next_turn()
            prefix = "Agentplane inbox notice: "
            notices = [json.loads(text.removeprefix(prefix)) for text in request.user_texts if text.startswith(prefix)]
            assert notices, "the notice did not reach the model"

            inbox = json_format.Parse(
                await mailbox("ReadMailbox", {"limit": 100}), session_dispatcher_pb2.ReadMailboxResponse()
            )
            through = max(
                notice["through_at_preparation"] for notice in notices if notice["inbox_id"] == inbox.mailbox.mailbox_id
            )
            terminal = next(
                (
                    entry
                    for entry in reversed(inbox.entries)
                    if entry.cursor <= through
                    and entry.event.provider == "actions"
                    and entry.event.source_event_key.startswith(f"{request_id}:")
                ),
                None,
            )
            if terminal is None:
                continue
            event = json_format.Parse(terminal.event.payload, action_service_pb2.ActionEvent())
            if event.state != action_service_pb2.ACTION_STATE_SUCCEEDED:
                continue

            assert list(terminal.event.subscription_ids) == [subscription.subscription_id]
            acknowledged = await mailbox("AcknowledgeMailbox", {"throughCursor": str(terminal.cursor)})
            break
    receipt = json_format.Parse(acknowledged, session_dispatcher_pb2.AcknowledgeMailboxResponse())
    assert receipt.mailbox.acknowledged == terminal.cursor
