"""HTTP contract checks against the real Go app process."""

from __future__ import annotations

import errno
import socket
from uuid import uuid4

import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import ParseDict

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import results, rpc_stream
from agentplane.app.testing.replication_process import AppProcess, spawn_go_app
from agentplane.controlplane.environments.testing.sandboxcluster.kubernetes import SandboxCluster
from agentplane.controlplane.environments.v1 import environment_service_pb2
from util.net import listen_tcp

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


async def test_go_app_serves_a_parent_owned_listener(empty_postgres_url: str, sandbox: SandboxCluster) -> None:
    # The normal serving path must migrate a fresh database before it reports readiness.
    with listen_tcp() as listener:
        config: dict[str, object] = {
            "database_url": empty_postgres_url,
            "kubeconfig": str(sandbox.server.kubeconfig),
            "sandbox_namespace": sandbox.namespace,
        }
        async with spawn_go_app(config, listener=listener) as app:
            assert app.url == f"http://{listener.host}:{listener.port}"
            async with httpx.AsyncClient() as client:
                assert (await client.get(app.url + "/readyz")).status_code == 204
            with socket.socket() as competing:
                with pytest.raises(OSError, match="Address already in use") as occupied:
                    competing.bind((listener.host, listener.port))
                assert occupied.value.errno == errno.EADDRINUSE
        # The child consumes its inherited copy; the caller still owns its socket.
        assert listener.socket.fileno() >= 0
        assert listener.socket.getsockname() == (listener.host, listener.port)


async def test_go_app_serves_environment_and_thread_views_from_generated_contract(http: httpx.AsyncClient) -> None:
    environments: list[environment_service_pb2.EnvironmentDescriptor] = []
    async with rpc_stream(http, "environments", "WatchEnvironments") as response:
        assert response.status_code == 200
        async for message in results(response):
            frame = ParseDict(message, environment_service_pb2.WatchEnvironmentsResponse())
            if frame.WhichOneof("frame") == "snapshot":
                environments.extend(frame.snapshot.environments)
            elif frame.WhichOneof("frame") == "snapshot_complete":
                break
    (listed,) = [row for row in environments if row.name == "test-runner"]
    environment_response = await rpc(http, "environments", "GetEnvironment", {"environmentUid": str(listed.uid)})
    assert environment_response.status_code == 200, environment_response.text
    environment = ParseDict(environment_response.json(), environment_service_pb2.EnvironmentDescriptor())
    assert (environment.name, environment.uid) == (listed.name, listed.uid)
    assert environment.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
    assert environment.kubernetes_diagnostics.HasField("pod")
    assert environment.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_NOT_READY
    assert environment.observed_state.readiness.reason == "NeverConnected"

    templates = await rpc(http, "environments", "ListEnvironmentTemplates")
    assert templates.status_code == 200, templates.text
    assert templates.json()["names"] == ["pod"]

    threads_response = await rpc(http, "app", "ListThreadMetadata")
    assert threads_response.status_code == 200, threads_response.text
    assert threads_response.json().get("threads", []) == []
    assert not threads_response.json().get("nextPageToken")


async def test_unknown_history_session_returns_not_found(http: httpx.AsyncClient) -> None:
    response = await rpc(http, "history", "ReadSessionEvents", {"sessionId": str(uuid4()), "limit": 128})
    assert response.status_code == 404, response.text
    error = response.json()
    assert error["code"] == "not_found"
    assert error["message"] == "session history not found"


async def test_policy_mutations_require_the_generated_operator_facade(
    app: AppProcess, sandbox: SandboxCluster, operator_auth: dict[str, str]
) -> None:
    async with httpx.AsyncClient(
        base_url=app.url, headers={**operator_auth, "Origin": app.url}, timeout=60
    ) as operator_client:
        for method, path in [
            ("POST", f"/sandboxes/{sandbox.name}/policy-bindings"),
            ("DELETE", "/policy-bindings/operator-grant"),
        ]:
            response = await operator_client.request(method, path)
            assert response.status_code == 404, response.text

        grant = await rpc(
            operator_client,
            "policy",
            "GrantIdentityPolicyBinding",
            {"identityName": "example", "identityUid": "identity-uid", "policySets": ["example"]},
        )
        assert grant.status_code == 403, grant.text

        revoke = await rpc(
            operator_client,
            "policy",
            "RevokeSandboxPolicyBinding",
            {"environmentUid": sandbox.uid, "bindingUid": "binding-uid"},
        )
        assert revoke.status_code == 403, revoke.text


async def test_go_app_exposes_configured_browser_views_over_http(http: httpx.AsyncClient) -> None:
    frontend = await rpc(http, "app", "GetFrontendConfig")
    assert frontend.status_code == 200, frontend.text
    assert frontend.json() == {}

    models = await rpc(http, "app", "ListModels")
    assert models.status_code == 200, models.text
    model_names = ["test-model-before", "test-model-after", "test-model", "test-claude-model", "test-codex-model"]
    assert models.json() == {
        "models": [
            {
                "model": name,
                "displayName": "Test " + name.removeprefix("test-").replace("-", " ").title(),
                "reasoningEfforts": ["low", "medium", "high"],
            }
            for name in model_names
        ],
        "harnesses": [{"harness": harness, "models": model_names} for harness in ("HARNESS_CLAUDE", "HARNESS_CODEX")],
    }

    presets = await rpc(http, "app", "ListSandboxPresets")
    assert presets.status_code == 200, presets.text
    assert presets.json() == {}


async def test_protected_go_routes_reject_requests_without_a_bearer_token(app: AppProcess) -> None:
    async with httpx.AsyncClient(base_url=app.url) as anonymous:
        response = await rpc(anonymous, "environments", "ListEnvironments", {"limit": 1})

    assert response.status_code == 401


async def test_protected_go_routes_reject_kubernetes_bearer(app: AppProcess, kubernetes_auth: dict[str, str]) -> None:
    async with httpx.AsyncClient(base_url=app.url, headers=kubernetes_auth) as kubernetes_client:
        response = await rpc(kubernetes_client, "environments", "ListEnvironments", {"limit": 1})

    assert response.status_code == 401


async def test_system_status_uses_generated_appservice_facade(http: httpx.AsyncClient) -> None:
    status = await rpc(http, "app", "GetSystemStatus")
    assert status.status_code == 200, status.text
    components = status.json().get("components")
    assert isinstance(components, list)
    assert components
    assert all(
        component["state"] in {"SYSTEM_COMPONENT_STATE_OK", "SYSTEM_COMPONENT_STATE_DOWN"}
        and isinstance(component.get("checkedAt"), str)
        for component in components
    )


if __name__ == "__main__":
    pytest_bazel.main()
