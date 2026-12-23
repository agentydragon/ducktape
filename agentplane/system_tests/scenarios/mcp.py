"""An operator links an OAuth-protected MCP server through Dex, and an agent submits an Action on it with
the `agentplane` CLI. The model is scripted: each turn runs one CLI command, whose receipt the scenario
reads back from what the harness sent the model. The k3s target runs Dex, the MCP servers and the Action
groups (`mcp_servers.py`)."""

from __future__ import annotations

import asyncio
import json
import shlex
from http import HTTPStatus
from uuid import uuid4

import httpx
import pytest
from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api.contracts import action_service_pb2, operator_action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.app.testing.connect import rpc
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.deployment import mcp_servers
from agentplane.system_tests.driver.action_cli import json_command
from agentplane.system_tests.driver.action_requests import assert_echoed_result
from agentplane.system_tests.driver.operator_login import (
    LoginBlockedError,
    OperatorCredentials,
    follow_dex_authorization,
)
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.sandbox import Sandboxes
from agentplane.system_tests.driver.scripted_agent import ScriptedAgent
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.retry import exception_attempts
from agentplane.testing.scripted_model import ShellCall, Text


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
    start_response = await rpc(
        operator_bff,
        "operator-actions",
        "StartMcpServerLinkage",
        operator_action_service_pb2.StartMcpServerLinkageRequest(server_id=server_id),
    )
    assert start_response.status_code == HTTPStatus.OK, start_response.text
    authorization_url = json_format.Parse(
        start_response.text, operator_action_service_pb2.StartMcpServerLinkageResponse()
    ).authorization_url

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
        async for attempt in exception_attempts(timeout=30, interval=1):
            with attempt:
                raw = await command(
                    json_command("notifications", "inbox", "read", session, "--after", "0", "--limit", "100")
                )
                inbox = json_format.Parse(raw, session_dispatcher_pb2.ReadMailboxResponse())
                events = [entry.event for entry in inbox.entries if entry.event.provider == "actions"]
                assert len(events) >= 3, events
                assert json.loads(events[-1].payload)["state"] == "succeeded", events

        assert list(events[-1].subscription_ids) == [subscription]
        await command(
            json_command("notifications", "inbox", "ack", session, "--through", str(inbox.entries[-1].cursor))
        )
        await agent.model.reply(request, Text("Read and acknowledged."))


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf
