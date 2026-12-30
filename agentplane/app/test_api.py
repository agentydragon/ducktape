"""HTTP contract checks against the real Go app process."""

from __future__ import annotations

import errno
import socket

import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import ParseDict

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import results, rpc_stream
from agentplane.app.testing.go_app import AppProcess, spawn_go_app
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from util.net import listen_tcp

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


async def test_go_app_serves_a_parent_owned_listener(empty_postgres_url: str, environment: EnvironmentCluster) -> None:
    # The normal serving path must migrate a fresh database before it reports readiness.
    with listen_tcp() as listener:
        config: dict[str, object] = {
            "database_url": empty_postgres_url,
            "kubeconfig": str(environment.server.kubeconfig),
            "kubevirt_console_namespace": environment.namespace,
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


async def test_go_app_serves_environment_and_session_views_from_generated_contract(http: httpx.AsyncClient) -> None:
    environments: list[environment_service_pb2.EnvironmentDescriptor] = []
    async with rpc_stream(http, "environments", "WatchEnvironments") as response:
        assert response.status_code == 200
        async for message in results(response):
            frame = ParseDict(message, environment_service_pb2.WatchEnvironmentsResponse())
            if frame.WhichOneof("frame") == "upsert":
                environments.append(frame.upsert)
            elif frame.WhichOneof("frame") == "caught_up":
                break
    (listed,) = [row for row in environments if row.name == "test-runner"]
    environment_response = await rpc(http, "environments", "GetEnvironment", {"environmentUid": str(listed.uid)})
    assert environment_response.status_code == 200, environment_response.text
    environment = ParseDict(environment_response.json(), environment_service_pb2.GetEnvironmentResponse()).environment
    assert (environment.name, environment.uid) == (listed.name, listed.uid)
    assert environment.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
    assert environment.kubernetes_diagnostics.HasField("pod")
    assert environment.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_NOT_READY
    assert environment.observed_state.readiness.reason == "NeverConnected"

    assert await SessionHTTP(http).metadata() == []


async def test_policy_mutations_require_the_generated_operator_facade(
    app: AppProcess, operator_auth: dict[str, str]
) -> None:
    async with httpx.AsyncClient(
        base_url=app.url, headers={**operator_auth, "Origin": app.url}, timeout=60
    ) as operator_client:
        grant = await rpc(
            operator_client,
            "policy",
            "GrantIdentityPolicyBinding",
            {"identityName": "example", "identityUid": "identity-uid", "policySets": ["example"]},
        )
        assert grant.status_code == 403, grant.text


if __name__ == "__main__":
    pytest_bazel.main()
