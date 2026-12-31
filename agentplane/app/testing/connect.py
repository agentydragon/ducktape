"""Connect unary requests for tests that exercise App with an authenticated HTTPX client."""

from typing import Any

import httpx
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message

_SERVICES = {
    "app": "agentplane.app.AppService",
    "actions": "agentplane.action_service.ActionService",
    "operator-actions": "agentplane.action_service.OperatorActionService",
    "web-push": "agentplane.action_service.WebPushService",
    "connections": "agentplane.mcp_edge.ConnectionService",
    "environments": "agentplane.environments.v1.EnvironmentService",
    "dispatcher": "agentplane.runner_gateway.dispatcher.SessionDispatcherService",
    "history": "agentplane.history_service.HistoryService",
    "threads": "agentplane.thread_service.api.threads.ThreadService",
    "policy": "agentplane.policy.v1.PolicyService",
    "egress": "agentplane.egress.EgressAdminService",
}


def procedure(service: str, method: str) -> str:
    prefix = "actions" if service in {"operator-actions", "web-push"} else service
    return f"/upstream/{prefix}/{_SERVICES[service]}/{method}"


async def rpc(
    client: httpx.AsyncClient, service: str, method: str, payload: dict[str, Any] | Message | None = None, **kwargs: Any
) -> httpx.Response:
    """Return the original response so callers can inspect status, headers and Connect errors."""
    headers = httpx.Headers(kwargs.pop("headers", None))
    headers["Connect-Protocol-Version"] = "1"
    body = MessageToDict(payload) if isinstance(payload, Message) else payload or {}
    return await client.post(procedure(service, method), json=body, headers=headers, **kwargs)


async def rpc_proto(client: httpx.AsyncClient, service: str, method: str, request: Message) -> httpx.Response:
    """Send a binary unary request like the browser, leaving status handling to the caller."""
    return await client.post(
        procedure(service, method),
        content=request.SerializeToString(),
        headers={"Connect-Protocol-Version": "1", "Content-Type": "application/proto", "Accept": "application/proto"},
    )
