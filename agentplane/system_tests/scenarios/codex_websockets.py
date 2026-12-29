"""Native Codex in Responses WebSocket mode, over the real egress sidecar, central proxy and LLM ingress.

Codex reaches a `ws://` target through `HTTP_PROXY` with `CONNECT`. The sidecar's LLM ingress route
must carry that tunnel's HTTP/1.1 upgrade, and ingress must stamp the caller's verified attribution
on the handshake as it does on HTTP calls.
"""

from __future__ import annotations

import asyncio
import json
from typing import Any
from uuid import uuid4

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.env.native.codex.testing import responses_sse
from agentplane.env.native.codex.testing.model import MODEL
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.agent import Agent
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.pod_setup import changed_pod_setup
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream

# gazelle:include_dep @pypi//protobuf

FIRST_REPLY = "CODEX_WEBSOCKET_FIRST_OK"
SECOND_INPUT = "Reply with exactly: CODEX_WEBSOCKET_SECOND_OK"
SECOND_REPLY = "CODEX_WEBSOCKET_SECOND_OK"


async def codex_continues_both_turns_on_one_attributed_socket(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    environments: Environments,
    scripted: ScriptedUpstream,
) -> None:
    name = f"systest-codex-ws-{uuid4().hex[:8]}"
    async with changed_pod_setup(cluster, name, _use_websockets):
        view = await environments(name)
        await _continue_both_turns(client, dispatcher, view, scripted)


def _use_websockets(_pod: dict[str, Any], runtime_config: dict[str, Any]) -> None:
    runtime_config["codex"]["config"]["model_providers.agentplane.supports_websockets"] = True


async def _continue_both_turns(
    client: Client,
    dispatcher: SessionDispatcherClient,
    view: environment_service_pb2.EnvironmentDescriptor,
    scripted: ScriptedUpstream,
) -> None:
    assert view.kubernetes_diagnostics.HasField("pod")
    harness = session_pb2.HARNESS_CODEX
    model_name = (await models_offered_for(client, [harness]))[harness]
    endpoint = scripted.responses(view.uid)
    agent = await Agent.create(client, dispatcher, environment=view, harness=harness, model=model_name)

    async with asyncio.TaskGroup() as turns:
        first_turn = turns.create_task(agent.run(f"Reply with exactly: {FIRST_REPLY}"))
        # A prewarm prepares the thread's state without sampling; the sampled call continues it.
        prewarm = await endpoint.await_next_socket_call()
        assert prewarm.request.generate is False, prewarm.request
        prewarmed = responses_sse.response_stream([], model=MODEL)
        await prewarm.send(prewarmed)
        first = await endpoint.await_next_socket_call()
        assert first.request.previous_response_id == responses_sse.response_id(prewarmed), first.request
        answered = responses_sse.response_stream([responses_sse.Message(FIRST_REPLY)], model=MODEL)
        await first.send(answered)
    assert FIRST_REPLY in first_turn.result().text, first_turn.result().transcript

    async with asyncio.TaskGroup() as turns:
        second_turn = turns.create_task(agent.run(SECOND_INPUT))
        # The next turn reuses the socket and sends only its new user message.
        second = await endpoint.await_next_socket_call()
        assert second.socket == first.socket
        assert second.request.previous_response_id == responses_sse.response_id(answered), second.request
        assert second.request.item_kinds == ["message:user"], second.request
        await second.send(responses_sse.response_stream([responses_sse.Message(SECOND_REPLY)], model=MODEL))
    assert SECOND_REPLY in second_turn.result().text, second_turn.result().transcript

    (handshake,) = endpoint.socket_handshakes
    # LLM ingress replaces caller headers with verified attribution (agentplane/llm_ingress/README.md).
    claims = json.loads({name.lower(): value for name, value in handshake.items()}["x-litellm-spend-logs-metadata"])
    assert claims["agentplane.environment_uid"] == view.uid, claims
