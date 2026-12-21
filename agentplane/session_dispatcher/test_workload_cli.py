"""Session admission over the workload CLI, using envtest for registration only."""

import asyncio
import json
import ssl
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, MessageToJson
from python.runfiles import Runfiles

from agentplane.egress.sidecar.config_pb2 import PlatformRoute, RouteTransport
from agentplane.egress.testing.sidecar_process import sidecar_process, sidecar_proxy
from agentplane.net.peertls.config import EGRESS_PROXY_URI, GATEWAY_SESSIONS_URI, SESSION_DISPATCHER_URI
from agentplane.policy_controller.testing.fixtures import run_policy_controllers
from agentplane.policy_controller.testing.policy_controller_process import POLICY_MANAGER_URI, PolicyControllers
from agentplane.proto import session_pb2
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.testing.connect_proxy import loopback_connect
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import issue_workload_leaf, server_tls_context
from testing.postgres import DatabaseNames

# gazelle:include_dep //agentplane/testing:native_gateway_fixtures
# gazelle:include_dep //agentplane/history_service/testing:fixtures
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.testing.native_gateway_fixtures", "agentplane.history_service.testing.fixtures")


@pytest.fixture
async def policy_controllers(
    api_server: KubernetesApiServer,
    tmp_path: Path,
    postgres_admin_url: str,
    database_names: DatabaseNames,
    history_certificate_crd: None,
) -> AsyncIterator[PolicyControllers]:
    async with run_policy_controllers(
        api_server, tmp_path, postgres_admin_url, database_names, workload_readers=frozenset({GATEWAY_SESSIONS_URI})
    ) as controllers:
        yield controllers


@pytest.fixture
async def sessions_url(
    gateway_service: DispatcherProcess, sandbox: SandboxCluster, tmp_path: Path
) -> AsyncIterator[str]:
    service = gateway_service.environment_service

    def leaf(name: str, uri: str) -> tuple[Path, Path]:
        directory = tmp_path / name
        directory.mkdir()
        return issue_workload_leaf(service.ca, uri, directory, dns_name="localhost")

    proxy_tls = server_tls_context(*leaf("proxy", EGRESS_PROXY_URI))
    proxy_tls.load_verify_locations(cafile=str(service.ca_file))
    proxy_tls.verify_mode = ssl.CERT_REQUIRED
    target = gateway_service.target
    route = PlatformRoute(
        service_prefixes=["/agentplane.runner_gateway.dispatcher.SessionDispatcher/"],
        upstream=target,
        transport=RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=SESSION_DISPATCHER_URI)),
    )
    async with (
        loopback_connect(target, port=int(target.rsplit(":", 1)[1]), proxy_tls=proxy_tls) as address,
        sidecar_process(
            proxy=sidecar_proxy(
                address, ca_file=service.ca_file, certificate=leaf("workload", sandbox.environment_runtime_identity_uri)
            ),
            platform_routes={"sessions": route},
        ) as sidecar,
    ):
        listener = sidecar.platform_route_listener
        yield f"http://{listener.host}:{listener.port}"


async def test_workload_session_binding(
    sessions_url: str, sandbox: SandboxCluster, dispatcher: SessionDispatcherClient, tmp_path: Path
) -> None:
    binary = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/cli/cmd/agentplane_/agentplane"

    async def cli(*args: str, denied: bool = False) -> dict[str, Any]:
        proc = await asyncio.create_subprocess_exec(
            binary,
            "--json",
            "session-dispatcher",
            *args,
            env={"AGENTPLANE_SESSIONS_URL": sessions_url},
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        output, _ = await proc.communicate()
        assert (proc.returncode != 0) == denied, output
        result = json.loads(output)
        assert isinstance(result, dict)
        return result

    identity = sandbox.execution_identity
    spec = session_pb2.SessionSpec(
        placement=session_pb2.SessionPlacement(
            environment_hosted=session_pb2.EnvironmentHostedPlacement(
                environment=session_pb2.ExactEnvironment(name=sandbox.name, uid=sandbox.uid),
                harness=session_pb2.HARNESS_CODEX,
            )
        ),
        model="test-model",
        cwd=str(tmp_path),
        reasoning_effort="low",
    )
    session_id = str(uuid4())
    create = (
        "create",
        session_id,
        "--sandbox",
        sandbox.name,
        "--sandbox-uid",
        sandbox.uid,
        "--identity",
        identity.name,
        "--identity-uid",
        identity.uid,
        "--spec",
        MessageToJson(spec),
    )
    refused = await cli(*create, denied=True)
    assert refused["error"]["code"] == "PERMISSION_DENIED", refused
    assert refused["error"]["source"] == "grpc"

    async with sandbox.policy_controller.client(POLICY_MANAGER_URI) as manager:
        await manager.create_policy_set(
            "bind",
            {
                "rules": [
                    {"type": "session_access", "operations": ["create"], "targetIdentity": {"uid": identity.uid}},
                    {
                        "type": "environment",
                        "operations": ["bind_session"],
                        "environments": [{"sandbox": {"uid": sandbox.uid}, "boundIdentity": {"self": True}}],
                    },
                ]
            },
        )
        await manager.create_policy_binding(
            "bind", {"subject": {"identity": {"name": identity.name}}, "policySetRefs": [{"name": "bind"}]}
        )
        async with asyncio.timeout(15):
            while True:
                binding = await manager.get_policy_binding("bind")
                if binding is not None and any(
                    c.type == "EnvironmentReady" and c.status == "True" for c in binding.status.conditions
                ):
                    break
                await asyncio.sleep(0.1)
        created = await cli(*create)
        assert created["sessionId"] == session_id
        retained = await dispatcher.get_session(session_id)
        assert retained.identity == identity
        assert retained.placement == spec.placement
        assert created["identity"] == MessageToDict(identity)
        await manager.delete_policy_binding("bind")

    # A fresh creation is denied again, but replay returns the original receipt.
    other_id = str(uuid4())
    denied = await cli("create", other_id, *create[2:], denied=True)
    assert denied["error"]["code"] == "PERMISSION_DENIED", denied
    recovered = await cli(*create)
    for field in ("sessionId", "identity", "createdAt"):
        assert recovered[field] == created[field]
    listed = await cli("list")
    assert not any(row["sessionId"] == other_id for row in listed["sessions"])
    (existing,) = [row for row in listed["sessions"] if row["sessionId"] == session_id]
    assert existing["identity"] == created["identity"]


if __name__ == "__main__":
    pytest_bazel.main()
