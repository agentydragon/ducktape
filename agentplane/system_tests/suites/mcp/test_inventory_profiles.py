"""Environment inventory uses the authority selected for an Action through the real MCP edge."""

import asyncio
from contextlib import AsyncExitStack
from functools import partial
from typing import Any
from uuid import uuid4

import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import ParseDict
from more_itertools import one

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.app.testing.client import Client
from agentplane.environments.v1 import environment_service_pb2
from agentplane.mcp_edge.api.connection import connection_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.deployment.stack import Stack
from agentplane.system_tests.driver.action_requests import action_request, decide_pending_action
from agentplane.system_tests.driver.app_sandbox import suspend_and_delete
from agentplane.system_tests.driver.identity import scenario_identity
from agentplane.system_tests.driver.mcp_connection import ExternalMCPSession, connected_session
from agentplane.system_tests.driver.operator_login import OperatorCredentials, follow_dex_authorization
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)


async def _tool(session: ExternalMCPSession, name: str, arguments: dict[str, Any]) -> dict[str, Any]:
    result = await session.call_tool(name, arguments)
    content = result.structured_content
    assert not result.is_error, content
    assert isinstance(content, dict), content
    return content


async def _submit_list(session: ExternalMCPSession, profile_id: str) -> str:
    receipt = await _tool(
        session,
        "request_action",
        {
            "request": {
                "idempotency_key": str(uuid4()),
                "action": {"group": "environments", "name": "list"},
                "arguments": {"limit": 10},
                "title": "Read one page of Environment inventory",
                "execution_profile_id": profile_id,
            },
            "respond_with": "receipt",
        },
    )
    assert receipt["execution_profile"]["id"] == profile_id
    request_id = receipt["id"]
    assert isinstance(request_id, str)
    return request_id


def _target_key(target: identity_pb2.EnvironmentTarget) -> tuple[str, str, str]:
    return target.namespace, target.name, target.uid


async def _inventory(session: ExternalMCPSession, request_id: str) -> set[tuple[str, str, str]]:
    async with asyncio.timeout(90):
        while True:
            content = await _tool(
                session,
                "get_action_result",
                {"request_id": request_id, "wait": {"wait_seconds": 30, "wait_until": "terminal"}},
            )
            if "request_id" not in content:
                inventory = ParseDict(content, environment_service_pb2.ListEnvironmentsResponse())
                assert not inventory.next_page_token
                return {_target_key(item.target) for item in inventory.items}
            assert content["state"] in {"allowed", "dispatching", "running"}, content


@pytest.mark.scripted_model
@pytest.mark.timeout(600)
async def test_inventory_profile_changes_visibility_only_after_operator_approval(
    pytestconfig: pytest.Config,
    deployment: Stack,
    operator_bff: httpx.AsyncClient,
    operator_credentials: OperatorCredentials,
    base_url: str,
) -> None:
    if pytestconfig.option.showlocals:
        pytest.fail("Disable pytest local-variable dumps before external OAuth", pytrace=False)
    assert deployment.mcp_fixtures is not None
    assert deployment.token is not None
    cluster = deployment.cluster

    callers = await operator_bff.get("/upstream/connections/v1/operator/connection-identities")
    callers.raise_for_status()
    handles = ParseDict(callers.json(), connection_service_pb2.ListConnectionIdentitiesResponse())
    caller = one(handle for handle in handles.identities if handle.name == "mcp-edge-test-caller")

    async with (
        Client.connect(base_url=base_url, token=deployment.token) as app,
        scenario_identity(cluster, "test-inventory-foreign", []) as foreign_identity,
        AsyncExitStack() as cleanup,
        connected_session(
            server=deployment.mcp_fixtures.mcp_edge_url,
            operator=operator_bff,
            authorize_upstream=partial(
                follow_dex_authorization,
                credentials=operator_credentials,
                callback_origin=httpx.URL(deployment.mcp_fixtures.mcp_edge_url).copy_with(path="/"),
                callback_path="/auth/callback",
            ),
            identity=caller,
            ca_bundle=deployment.mcp_fixtures.ca_bundle,
        ) as session,
    ):

        async def create_environment(name: str, identity: str) -> identity_pb2.EnvironmentTarget:
            target = await app.create_sandbox(
                environment_service_pb2.CreateEnvironmentRequest(name=name, template=POD_TEMPLATE, identity=identity)
            )
            cleanup.push_async_callback(suspend_and_delete, cluster, app, target.name, target.uid)
            return target

        async with asyncio.timeout(30):
            while True:
                view = await _tool(session, "get_action_policy", {"include_fields": ["synced", "auto_approve_if"]})
                policies = [rule["policy"] for rule in view["auto_approve_if"]]
                if view["synced"] and policies == [
                    {
                        "type": "exact_actions",
                        "actions": {"environments": ["list"]},
                        "execution_profile_id": "caller-inventory",
                    }
                ]:
                    break
                await asyncio.sleep(0.2)

        foreign = await create_environment("test-inventory-foreign", foreign_identity["name"])
        foreign_only = await _submit_list(session, "caller-inventory")
        assert await _inventory(session, foreign_only) == set()

        owned = await create_environment("test-inventory-owned", caller.name)
        own_list = await _submit_list(session, "caller-inventory")
        assert await _inventory(session, own_list) == {_target_key(owned)}
        receipt = action_request(await operator_bff.get(f"/upstream/actions/v1/action-requests/{own_list}"))
        assert receipt.decision.WhichOneof("decider") == "policy"

        elevated = await _submit_list(session, "service-inventory")
        assert await _tool(session, "get_action_result", {"request_id": elevated}) == {
            "request_id": elevated,
            "state": "decision_pending",
        }
        pending = await decide_pending_action(operator_bff, elevated, action_service_pb2.VERDICT_ALLOW)
        assert not pending.HasField("execution")
        assert await _inventory(session, elevated) == {_target_key(owned), _target_key(foreign)}
        receipt = action_request(await operator_bff.get(f"/upstream/actions/v1/action-requests/{elevated}"))
        assert receipt.decision.WhichOneof("decider") == "operator"


if __name__ == "__main__":
    pytest_bazel.main()
