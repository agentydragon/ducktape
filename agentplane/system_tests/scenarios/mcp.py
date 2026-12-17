"""Agents submit Actions with the `agentplane` CLI: MCP-backed ones, and the orchestration_v1 group's
launches of Sandboxes they then drive. An operator links an OAuth-protected MCP server through Dex and
decides what waits for them. The model is scripted: each turn runs one CLI command, whose receipt the
scenario reads back from what the harness sent the model. The k3s target runs Dex, the MCP servers and
the Action groups (`mcp_servers.py`)."""

from __future__ import annotations

import asyncio
import json
import shlex
from http import HTTPStatus
from uuid import UUID, uuid4

import httpx
import pytest
from google.protobuf import json_format
from more_itertools import one
from tenacity import AsyncRetrying, stop_after_delay, wait_fixed

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.crd_group import GROUP
from agentplane.proto import identity_pb2, session_pb2
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.deployment import mcp_servers
from agentplane.system_tests.driver.action_cli import CLI, json_command, submission
from agentplane.system_tests.driver.action_requests import assert_echoed_result, decide_pending_action
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, TURN_SECONDS, WORKING_DIRECTORY
from agentplane.system_tests.driver.app_sandbox import suspend_and_delete, wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import LAUNCH_DEFAULT_POLICY_SETS, get_identity
from agentplane.system_tests.driver.operator_login import (
    LoginBlockedError,
    OperatorCredentials,
    follow_dex_authorization,
)
from agentplane.system_tests.driver.policy_objects import POLICY_SYNC_SECONDS, PolicyObjects
from agentplane.system_tests.driver.policy_service import policy_client
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, POD_TEMPLATE, Sandboxes
from agentplane.system_tests.driver.scripted_agent import ScriptedAgent, play_cli_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.scripted_model import ShellCall, Text

# The key of the orchestration_v1 group in every deployment that offers it (cluster/cdk8s/agentplane/actions.py).
ORCHESTRATION_GROUP = "orchestration_v1"


async def _submit_echo(
    agent: ScriptedAgent, group: str, message: str, *, wait: bool
) -> action_service_pb2.ActionRequest:
    return await agent.submit(group, mcp_servers.ECHO, {"message": message}, title="Echo a test marker", wait=wait)


async def operator_links_oauth_mcp_server(
    operator_bff: httpx.AsyncClient,
    operator_credentials: OperatorCredentials,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Sandboxes,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
    policy_objects: PolicyObjects,
    *,
    server_id: str,
) -> None:
    """Links the OAuth-protected MCP server through Dex and executes its protected tool."""
    start_response = await operator_bff.post(
        f"/upstream/actions/v1/operator/mcp-servers/{server_id}/linkage/start", json={"scopes": []}
    )
    assert start_response.status_code == HTTPStatus.OK, start_response.text
    authorization_url = start_response.json()["authorizationUrl"]

    try:
        async with httpx.AsyncClient(follow_redirects=False, timeout=30) as dex_browser:
            state, code = await follow_dex_authorization(
                authorization_url,
                dex_browser,
                operator_credentials,
                callback_origin=operator_bff.base_url,
                callback_path="/mcp-linkage/callback",
            )
    except LoginBlockedError as exc:
        pytest.fail(str(exc), pytrace=False)

    callback = await operator_bff.get("/mcp-linkage/callback", params={"state": state, "code": code})
    assert callback.status_code == HTTPStatus.SEE_OTHER, callback.text

    view = await sandbox(f"systest-oauth-mcp-{harness}")
    set_name, binding_name = await policy_objects.bind(
        view, "oauth-echo", [{"type": "exact_actions", "actions": {server_id: [mcp_servers.ECHO]}}]
    )
    agent = await ScriptedAgent.create(
        client, dispatcher, view, harness=harness, model=offered_model, upstream=scripted
    )
    await policy_objects.wait_for_effective_policy(
        agent.read_action_policy, identity_name=view.identity_name, binding_sets={binding_name: {set_name}}
    )
    marker = f"MCP-OAUTH-{uuid4()}"
    receipt = await _submit_echo(agent, server_id, marker, wait=True)
    assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED
    assert receipt.HasField("execution")
    assert_echoed_result(receipt.execution.result, marker)
    await _verify_action_replay(agent, receipt.id)


async def _verify_action_replay(agent: ScriptedAgent, request_id: str) -> None:
    """Subscribe after completion. Keep the turn open until the replay is acknowledged."""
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
        assert json.loads(await command(subscribe))["id"] == subscription
        async for attempt in AsyncRetrying(stop=stop_after_delay(30), wait=wait_fixed(1), reraise=True):
            with attempt:
                raw = await command(
                    json_command("notifications", "inbox", "read", session, "--after", "0", "--limit", "100")
                )
                inbox = json_format.Parse(raw, session_dispatcher_pb2.ReadMailboxResponse())
                events = [entry.event for entry in inbox.entries if entry.event.provider == "actions"]
                assert len(events) >= 3, events
                assert json.loads(events[-1].payload)["state"] == "succeeded", events

        assert all(list(event.subscription_ids) == [subscription] for event in events)
        assert [event.source_event_key for event in events] == [
            f"subscription-decision:{subscription}",
            *(f"{request_id}:{i}" for i in range(1, len(events))),
        ]
        await command(
            json_command("notifications", "inbox", "ack", session, "--through", str(inbox.entries[-1].cursor))
        )
        await agent.model.reply(request, Text("Read and acknowledged."))


async def launcher_drives_only_the_sandbox_it_launched(
    cluster: Cluster,
    operator_bff: httpx.AsyncClient,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Sandboxes,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
    policy_objects: PolicyObjects,
    sandbox_prefix: str,
) -> None:
    """Launch and drive a child by Identity, check directionality and revoke by deleting the launch."""
    launcher_view = await sandbox(f"{sandbox_prefix}-launcher-{harness}")
    launcher = await ScriptedAgent.create(
        client, dispatcher, launcher_view, harness=harness, model=offered_model, upstream=scripted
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
    await decide_pending_action(operator_bff, launch.id, action_service_pb2.VERDICT_ALLOW)
    launched = await launcher.run("actions", "wait", str(launch.id))
    assert launched.state == action_service_pb2.ACTION_STATE_SUCCEEDED, launched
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
        launcher_identity = await get_identity(cluster, launcher_view.identity_name)
        launcher_binding = await policy_objects.get_binding(f"{name}.launcher")
        assert json_format.MessageToDict(launcher_binding.spec.subject) == {
            "identity": {"name": launcher_view.identity_name, "uid": launcher_identity.uid}
        }
        assert [ref.name for ref in launcher_binding.spec.policy_set_refs] == [f"{name}.launcher"]
        launcher_set = await policy_objects.get_policy_set(f"{name}.launcher")
        assert [(ref.name, ref.uid) for ref in launcher_binding.spec.policy_set_refs] == [
            (f"{name}.launcher", launcher_set.identity.uid)
        ]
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
        assert json_format.MessageToDict(launcher_set.spec)["rules"] == [
            {"type": "session_access", "targetIdentity": execution, "operations": ["control", "create"]},
            {
                "type": "environment",
                "operations": ["bind_session", "read"],
                "environments": [{"sandbox": target, "boundIdentity": execution}],
            },
        ]
        async with policy_client(cluster) as policy:
            bindings = await policy.bindings_for_identity(launched_identity.uid)
        identity_binding = one(
            binding for binding in bindings if binding.labels.get(f"{GROUP}/identity-uid") == launched_identity.uid
        )
        assert json_format.MessageToDict(identity_binding.spec.subject) == {
            "identity": {"name": name, "uid": launched_identity.uid}
        }
        assert [ref.name for ref in identity_binding.spec.policy_set_refs] == sorted(LAUNCH_DEFAULT_POLICY_SETS)
        assert identity_binding.subject_identity_uid == launched_identity.uid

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
                "history", "read_turns", {**session, "count": 1}, title="Read a test Session's turns", wait=True
            ),
        )
        assert own.state == action_service_pb2.ACTION_STATE_SUCCEEDED, own
        assert "error" not in json_format.MessageToDict(own.execution.result), own
        async for attempt in AsyncRetrying(stop=stop_after_delay(TURN_SECONDS), wait=wait_fixed(1), reraise=True):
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

        read = await launcher.submit(
            "history", "read_turns", {**session, "count": 1}, title="Read a test Session's turns", wait=True
        )
        assert read.state == action_service_pb2.ACTION_STATE_SUCCEEDED, read
        state = json_format.MessageToDict(read.execution.result)
        assert "error" not in state, state
        turn = state["turns"][0]
        assert turn["turn_id"] == outcome["turn"]["turn_id"]
        assert turn["input"] == [{"text": "Run the test command.", "command_ids": [command_id]}]
        assert turn["tool_calls"]
        assert turn["status"] == "TURN_STATUS_COMPLETED"
        assert turn["final_assistant_message"] == "Done."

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
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(POLICY_SYNC_SECONDS), wait=wait_fixed(1), reraise=True
        ):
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
