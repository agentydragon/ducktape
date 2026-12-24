"""An agent launches a Sandbox through the orchestration_v1 Actions, then creates and drives a Session in it.

The model is scripted: each turn runs one `agentplane` CLI command, whose receipt the scenario reads back
from what the harness sent the model. `//agentplane/action_service/orchestration_v1:executor_test` pins
the Identity, PolicySet and PolicyBinding a launch writes; this scenario checks that they work on a
running cluster. The launcher also subscribes to its finished launch and reads the replayed Action events
from its mailbox."""

from __future__ import annotations

import asyncio
import json
import shlex
from uuid import UUID, uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.history_service.api.history import history_service_pb2
from agentplane.proto import event_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.action_cli import CLI, json_command, submission
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, TURN_SECONDS, WORKING_DIRECTORY
from agentplane.system_tests.driver.app_sandbox import suspend_and_delete, wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import LAUNCH_DEFAULT_POLICY_SETS, get_identity
from agentplane.system_tests.driver.policy_objects import POLICY_SYNC_SECONDS, PolicyObjects
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, POD_TEMPLATE, Sandboxes
from agentplane.system_tests.driver.scripted_agent import ScriptedAgent, play_cli_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.retry import exception_attempts
from agentplane.testing.scripted_model import ShellCall, Text

# The key of the orchestration_v1 group in every deployment that offers it (cluster/cdk8s/agentplane/actions.py).
ORCHESTRATION_GROUP = "orchestration_v1"


async def launcher_drives_only_the_sandbox_it_launched(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Sandboxes,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
    policy_objects: PolicyObjects,
    sandbox_prefix: str,
) -> None:
    """Launch and drive a child by Identity, and revoke the launcher's grants by deleting the launch."""
    launcher_view = await sandbox(f"{sandbox_prefix}-launcher-{harness}")
    # A rule of the operator's approves the launch. Operator decisions through the App are covered by
    # `//agentplane/app:test_action_api` and `//agentplane/action_service/cmd:integration_test`.
    set_name, binding_name = await policy_objects.bind(
        launcher_view, "launch", [{"type": "exact_actions", "actions": {ORCHESTRATION_GROUP: ["launch_sandbox"]}}]
    )
    launcher = await ScriptedAgent.create(
        client, dispatcher, launcher_view, harness=harness, model=offered_model, upstream=scripted
    )
    await policy_objects.wait_for_effective_policy(
        launcher.read_action_policy, identity_name=launcher_view.identity_name, binding_sets={binding_name: {set_name}}
    )
    name = f"{sandbox_prefix}-launched-{harness}"
    launcher_grants = ["session_create", "session_control"]
    launch = await launcher.submit(
        ORCHESTRATION_GROUP,
        "launch_sandbox",
        {
            "name": name,
            "template": POD_TEMPLATE,
            "policy_sets": list(LAUNCH_DEFAULT_POLICY_SETS),
            "launcher_grants": launcher_grants,
        },
        title="Launch a test Sandbox",
        wait=False,
    )
    launched = await launcher.run("actions", "wait", str(launch.id))
    assert launched.state == action_service_pb2.ACTION_STATE_SUCCEEDED, launched
    await _verify_action_replay(launcher, str(launch.id))
    result = json_format.MessageToDict(launched.execution.result)
    target = result["sandbox"]
    assert result["launcher_grants"] == sorted(launcher_grants)
    assert target["name"] == name
    deleted = False
    try:
        environment_target = identity_pb2.EnvironmentTarget(name=target["name"], uid=target["uid"])
        view = await wait_until_running(client, environment_target)
        assert view.uid == target["uid"]
        assert view.identity_name == name
        assert view.kubernetes_diagnostics.HasField("pod")
        await policy_objects.wait_ready(f"{name}.launcher", "EnvironmentReady")
        launched_identity = await get_identity(cluster, name)
        # Resolve the execution Identity as the launcher, just as a real caller must do.
        descriptor = json.loads(
            await cluster.exec(
                launcher_view.kubernetes_diagnostics.pod.name,
                CLI,
                "--json",
                "environments",
                "get",
                name,
                target["uid"],
                container=ENVIRONMENT_RUNTIME_CONTAINER,
            )
        )
        execution = {"name": descriptor["identity_name"], "uid": descriptor["identity_uid"]}
        assert execution == {"name": name, "uid": launched_identity.uid}

        session_id = str(uuid4())
        session = {"session_id": session_id}
        spec = {
            "harness": session_pb2.Harness.Name(harness),
            "model": offered_model,
            "cwd": WORKING_DIRECTORY,
            "reasoning_effort": "low",
        }
        opened = await launcher.submit(
            "sessions",
            "create",
            {
                **session,
                "spec": spec,
                "execution_identity": execution,
                "target": json_format.MessageToDict(environment_target),
            },
            title="Create a test Session",
            wait=True,
        )
        assert opened.state == action_service_pb2.ACTION_STATE_SUCCEEDED, opened
        await client.wait_for_thread_projection(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
        command_id = str(uuid4())
        sent = await launcher.submit(
            "sessions",
            "submit_input",
            {**session, "command_id": command_id, "text": "Run the test command."},
            title="Send test input",
            wait=True,
        )
        assert sent.state == action_service_pb2.ACTION_STATE_SUCCEEDED, sent

        # The child can read its own Session.
        own = await play_cli_turn(
            scripted.model(view.kubernetes_diagnostics.pod.name, harness),
            *submission(
                "history", "list_session_turns", {**session, "limit": 1}, title="List a test Session's turns", wait=True
            ),
        )
        assert own.state == action_service_pb2.ACTION_STATE_SUCCEEDED, own
        async for attempt in exception_attempts(timeout=TURN_SECONDS, interval=1):
            with attempt:
                thread = await client.wait_for_thread_projection(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
                assert thread.last_turn_status == "TURN_STATUS_COMPLETED", thread

        waited = await launcher.submit(
            "history",
            "wait_for_turn",
            {**session, "wait_seconds": 30},
            title="Wait for a test Session's turn",
            wait=True,
        )
        assert waited.state == action_service_pb2.ACTION_STATE_SUCCEEDED, waited
        outcome = json_format.MessageToDict(waited.execution.result)
        assert outcome["completed"] is True
        assert outcome["turn"]["status"] == "TURN_STATUS_COMPLETED"

        listed = await launcher.submit(
            "history", "list_session_turns", {**session, "limit": 1}, title="List a test Session's turns", wait=True
        )
        assert listed.state == action_service_pb2.ACTION_STATE_SUCCEEDED, listed
        turn = one(
            json_format.ParseDict(
                json_format.MessageToDict(listed.execution.result), history_service_pb2.ListSessionTurnsResponse()
            ).turns
        )
        assert turn.turn_id == outcome["turn"]["turn_id"]
        assert turn.status == event_pb2.TURN_STATUS_COMPLETED
        read = await launcher.submit(
            "history",
            "read_session_events",
            {
                **session,
                "turns": {"turn_ids": [turn.turn_id]},
                "kinds": [
                    "EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED",
                    "EVENT_KIND_ITEM_STARTED",
                    "EVENT_KIND_ITEM_COMPLETED",
                ],
                "limit": 1000,
            },
            title="Read a test Session's turn",
            wait=True,
        )
        assert read.state == action_service_pb2.ACTION_STATE_SUCCEEDED, read
        events = [
            entry.event
            for entry in json_format.ParseDict(
                json_format.MessageToDict(read.execution.result), history_service_pb2.ReadSessionEventsResponse()
            ).entries
        ]
        confirmed = one(
            event.harness_user_message_confirmed for event in events if event.HasField("harness_user_message_confirmed")
        )
        assert (confirmed.text, list(confirmed.origin_command_ids)) == ("Run the test command.", [command_id])
        items = {
            event.item_started.item_id: event.item_started.kind for event in events if event.HasField("item_started")
        }
        assert event_pb2.ITEM_KIND_TOOL_CALL in items.values()
        answers = [
            event.item_completed.text
            for event in events
            if event.HasField("item_completed")
            and items[event.item_completed.item_id] == event_pb2.ITEM_KIND_ASSISTANT_TEXT
        ]
        assert answers[-1] == "Done."

        receipt = await launcher.submit(
            "sessions", "get_dispatch", {"command_id": command_id}, title="Check input delivery", wait=True
        )
        assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, receipt
        dispatch = json_format.MessageToDict(receipt.execution.result)["dispatch"]
        assert dispatch["session_id"] == session_id
        assert dispatch["state"] == "DELIVERY_STATE_RUNNER_ADMITTED"

        await suspend_and_delete(cluster, client, name, view.uid)
        deleted = True
        # Retained History is independent of Sandbox deletion. Wait for the
        # History policy reader to observe withdrawal of the launcher grant.
        async for attempt in exception_attempts(timeout=POLICY_SYNC_SECONDS, interval=1):
            with attempt:
                revoked = await launcher.submit(
                    "history", "get_session_summary", session, title="Check revoked History read", wait=True
                )
                assert revoked.state == action_service_pb2.ACTION_STATE_FAILED, revoked
                assert revoked.execution.error.kind == action_service_pb2.EXECUTION_ERROR_KIND_TARGET_NOT_FOUND
    finally:
        if not deleted:
            await suspend_and_delete(cluster, client, name, target["uid"])


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf


async def _verify_action_replay(agent: ScriptedAgent, request_id: str) -> None:
    """Subscribe after completion. Keep the turn open until the replay is acknowledged, so the notice
    wakes no new turn."""
    session = str(agent.agent.thread_id)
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

        subscription = json.loads(await command(subscribe))["id"]
        async for attempt in exception_attempts(timeout=30, interval=1):
            with attempt:
                raw = await command(
                    json_command("notifications", "inbox", "read", session, "--after", "0", "--limit", "100")
                )
                inbox = json_format.Parse(raw, session_dispatcher_pb2.ReadMailboxResponse())
                events = [entry.event for entry in inbox.entries if entry.event.provider == "actions"]
                assert events
                assert json.loads(events[-1].payload)["state"] == "succeeded", events

        assert list(events[-1].subscription_ids) == [subscription]
        await command(
            json_command("notifications", "inbox", "ack", session, "--through", str(inbox.entries[-1].cursor))
        )
        await agent.model.reply(request, Text("Read and acknowledged."))
