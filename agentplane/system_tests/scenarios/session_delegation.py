"""One Identity creates and drives a Session of another through the `sessions`, `history` and `history_wait` Actions,
and reads the PolicySet granting it that through the `policy` Actions without being able to grant itself more.

The model is scripted: each turn runs one `agentplane` CLI command, whose receipt the scenario reads back
from what the harness sent the model. The delegator also subscribes to its finished create Action and reads
the replayed Action events from its mailbox."""

from __future__ import annotations

import asyncio
import json
import shlex
from typing import Any
from uuid import UUID, uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE, CLI, json_command, submission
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
    await policy_objects.create_set(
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
    await policy_objects.create_binding(grant, environment=delegator_view, policy_sets=[grant])
    await policy_objects.wait_ready(grant, "EnvironmentReady")
    delegator = await ScriptedAgent.create(
        client, dispatcher, delegator_view, harness=harness, model=offered_model, upstream=scripted
    )
    # Resolve the execution Identity as the delegator, just as a real caller must do.
    descriptor = json.loads(
        await cluster.exec(
            delegator_view.kubernetes_diagnostics.pod.name,
            CLI,
            "--json",
            "environments",
            "get",
            "--uid",
            worker_view.uid,
            container=ENVIRONMENT_RUNTIME_CONTAINER,
        )
    )
    execution = {"uid": descriptor["identity_uid"]}
    assert execution == {"uid": worker.uid}

    listed = await _submit_from_shell(
        cluster, delegator_view, "policy", "ListPolicySetNames", {}, title="List PolicySets"
    )
    assert listed.state == action_service_pb2.ACTION_STATE_SUCCEEDED, listed
    assert grant in json_format.MessageToDict(listed.execution.result)["names"]
    delegator_identity = await environment_identity(cluster, delegator_view)
    widened = await _submit_from_shell(
        cluster,
        delegator_view,
        "policy",
        "GrantIdentityPolicyBinding",
        {"identity_uid": delegator_identity.uid, "policy_sets": [grant]},
        title="Grant a test PolicySet as the caller",
    )
    assert widened.state == action_service_pb2.ACTION_STATE_SUCCEEDED, widened
    rpc_error = json_format.MessageToDict(widened.execution.result).get("rpc_error", {})
    assert rpc_error.get("code") == "PERMISSION_DENIED", widened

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
    opened = await delegator.submit(
        "sessions",
        "CreateSession",
        {**session, "spec": spec, "identity": execution},
        profile=CALLER_PROFILE,
        title="Create a test Session",
        wait=True,
    )
    assert opened.state == action_service_pb2.ACTION_STATE_SUCCEEDED, opened
    await _verify_action_replay(delegator, str(opened.id))
    await client.wait_for_session_view(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
    command_id = str(uuid4())
    sent = await delegator.submit(
        "sessions",
        "SubmitInput",
        {**session, "command_id": command_id, "text": "Run the test command."},
        profile=CALLER_PROFILE,
        title="Send test input",
        wait=True,
    )
    assert sent.state == action_service_pb2.ACTION_STATE_SUCCEEDED, sent

    # The worker can read its own Session.
    own = await play_cli_turn(
        scripted.model(worker_view.uid, harness),
        *submission(
            "history",
            "ListSessionTurns",
            {**session, "limit": 1},
            profile=CALLER_PROFILE,
            title="List a test Session's turns",
            wait=True,
        ),
    )
    assert own.state == action_service_pb2.ACTION_STATE_SUCCEEDED, own
    async for attempt in exception_attempts(timeout=TURN_SECONDS, interval=1):
        with attempt:
            session_view = await client.wait_for_session_view(UUID(session_id), timeout_s=RUNNER_ANSWERS_SECONDS)
            assert session_view.last_turn_status == "TURN_STATUS_COMPLETED", session_view

    waited = await delegator.submit(
        "history_wait",
        "wait_for_turn",
        {**session, "wait_seconds": 30},
        profile=CALLER_PROFILE,
        title="Wait for a test Session's turn",
        wait=True,
    )
    assert waited.state == action_service_pb2.ACTION_STATE_SUCCEEDED, waited
    outcome = json_format.MessageToDict(waited.execution.result)
    assert outcome["completed"] is True
    assert outcome["turn"]["status"] == "TURN_STATUS_COMPLETED"

    # The delegator has read the worker's History through its grant. The Gateway integration
    # test checks turn selection and event contents through the CLI for both worker types.
    receipt = await delegator.submit(
        "sessions",
        "GetDispatch",
        {"command_id": command_id},
        profile=CALLER_PROFILE,
        title="Check input delivery",
        wait=True,
    )
    assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, receipt
    dispatch = json_format.MessageToDict(receipt.execution.result)["dispatch"]
    assert dispatch["session_id"] == session_id
    assert dispatch["state"] == "DELIVERY_STATE_RUNNER_ADMITTED"

    await policy_objects.delete_binding(grant)
    # Wait for the History policy reader to observe the withdrawal.
    async for attempt in exception_attempts(timeout=POLICY_SYNC_SECONDS, interval=1):
        with attempt:
            revoked = await delegator.submit(
                "history",
                "GetSessionSummary",
                session,
                profile=CALLER_PROFILE,
                title="Check revoked History read",
                wait=True,
            )
            assert revoked.state == action_service_pb2.ACTION_STATE_SUCCEEDED, revoked
            assert json_format.MessageToDict(revoked.execution.result).get("rpc_error", {}).get("code") == "NOT_FOUND"


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf


async def _submit_from_shell(
    cluster: Cluster,
    view: environment_service_pb2.EnvironmentDescriptor,
    group: str,
    action: str,
    arguments: dict[str, Any],
    *,
    title: str,
) -> action_service_pb2.ActionRequest:
    """Submit one caller-profile Action from `view`'s Environment shell, with no model turn, and wait for its result."""
    output = await cluster.exec(
        view.kubernetes_diagnostics.pod.name,
        CLI,
        "--json",
        *submission(group, action, arguments, profile=CALLER_PROFILE, title=title, wait=True),
        container=ENVIRONMENT_RUNTIME_CONTAINER,
    )
    return json_format.Parse(
        one(line for line in output.splitlines() if line.startswith("{")), action_service_pb2.ActionRequest()
    )


async def _verify_action_replay(agent: ScriptedAgent, request_id: str) -> None:
    """Subscribe after completion. Keep the turn open until the replay is acknowledged, so the notice
    wakes no new turn."""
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

        subscription = json.loads(await command(subscribe))["id"]
        async for attempt in exception_attempts(timeout=30, interval=1):
            with attempt:
                raw = await command(
                    json_command("rpc", "sessions", "ReadMailbox", json.dumps({"sessionId": session, "limit": 100}))
                )
                inbox = json_format.Parse(raw, session_dispatcher_pb2.ReadMailboxResponse())
                events = [entry.event for entry in inbox.entries if entry.event.provider == "actions"]
                assert events
                assert json.loads(events[-1].payload)["state"] == "succeeded", events

        assert list(events[-1].subscription_ids) == [subscription]
        await command(
            json_command(
                "rpc",
                "sessions",
                "AcknowledgeMailbox",
                json.dumps({"sessionId": session, "throughCursor": str(inbox.entries[-1].cursor)}),
            )
        )
        await agent.model.reply(request, Text("Read and acknowledged."))
