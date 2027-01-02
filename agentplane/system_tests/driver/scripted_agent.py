"""Drive one Agent session with explicit `agentplane` CLI commands."""

from __future__ import annotations

import asyncio
import json
from dataclasses import dataclass
from typing import Any
from uuid import uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.action_cli import json_command, submission
from agentplane.system_tests.driver.agent import Agent
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.tracing import tracer
from agentplane.testing.scripted_model import ScriptedModel, ShellCall, Text


async def play_cli_turn(model: ScriptedModel[Any], *args: str) -> str:
    """Read the JSON line the harness reported after running one CLI command."""
    with tracer.start_as_current_span("system_test.mcp.turn"):
        call_id = f"agentplane-{uuid4().hex[:8]}"
        request = await model.request()
        await model.reply(request, ShellCall(call_id=call_id, command=json_command(*args)))
        request = await model.request()
        await model.reply(request, Text("Done."))
        reported = one(output for output in request.tool_outputs if output.call_id == call_id)
        return one(line for block in reported.blocks for line in block.splitlines() if line.startswith("{"))


@dataclass(frozen=True)
class ScriptedAgent:
    """An Agent session whose model the scenario scripts one CLI command at a time."""

    agent: Agent
    model: ScriptedModel[Any]

    @classmethod
    async def create(
        cls,
        client: Client,
        dispatcher: SessionDispatcherClient,
        environment: environment_service_pb2.EnvironmentDescriptor,
        *,
        harness: session_pb2.Harness,
        model: str,
        upstream: ScriptedUpstream,
    ) -> ScriptedAgent:
        assert environment.uid
        agent = await Agent.create(client, dispatcher, environment=environment, harness=harness, model=model)
        return cls(agent=agent, model=upstream.model(environment.uid, harness))

    async def rpc(self, group: str, method: str, arguments: dict[str, Any]) -> dict:
        result = json.loads(await self._command("rpc", group, method, json.dumps(arguments)))
        assert isinstance(result, dict), result
        return result

    async def _command(self, *args: str) -> str:
        """Run `agentplane ARGS` in the session and return its JSON line."""
        async with asyncio.TaskGroup() as turns:
            turns.create_task(self.agent.run(f"Run {json_command(*args)}"))
            # The TaskGroup waits for the turn to finish before this returns.
            return await play_cli_turn(self.model, *args)

    async def submit(
        self, group: str, action: str, arguments: dict[str, Any], *, profile: str | None, title: str
    ) -> action_service_pb2.ActionRequest:
        sent = json_format.Parse(
            await self._command(*submission(group, action, arguments, profile=profile, title=title)),
            action_service_pb2.SubmitActionRequestResponse(),
        )
        return json_format.Parse(
            await self._command("actions", "wait", sent.action_request.id),
            action_service_pb2.GetActionRequestResponse(),
        ).action_request

    async def read_action_policy(self) -> action_service_pb2.CallerActionPolicy:
        """Read the Action policy resolved for this session's Identity."""
        with tracer.start_as_current_span("system_test.mcp.identity_action_policy"):
            call_id = f"agentplane-{uuid4().hex[:8]}"
            async with asyncio.TaskGroup() as turns:
                turns.create_task(self.agent.run("Show the Action policy for this Identity."))
                request = await self.model.request()
                await self.model.reply(
                    request, ShellCall(call_id=call_id, command=json_command("rpc", "actions", "GetActionPolicy", "{}"))
                )
                response = await self.model.request()
                output = one(output for output in response.tool_outputs if output.call_id == call_id)
                line = one(line for block in output.blocks for line in block.splitlines() if line.startswith("{"))
                policy = action_service_pb2.GetActionPolicyResponse()
                json_format.Parse(line, policy)
                await self.model.reply(response, Text("Done."))
            return policy.action_policy
