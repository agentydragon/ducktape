"""Session admission over the workload CLI, using envtest for registration only."""

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, MessageToJson
from python.runfiles import Runfiles

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.egress.testing.sidecar_process import workload_cli_origin
from agentplane.history_service.testing.fixtures import workload_policy_controllers
from agentplane.net.peertls.config import SESSION_DISPATCHER_URI, SESSIONS_URI
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI
from agentplane.proto import session_pb2
from agentplane.testing.cli_services import rpc_services_env

# gazelle:include_dep //agentplane/testing:native_gateway_fixtures
# gazelle:include_dep //agentplane/history_service/testing:fixtures
# gazelle:include_dep @pypi//protobuf
pytest_plugins = ("agentplane.testing.native_gateway_fixtures", "agentplane.history_service.testing.fixtures")


policy_controllers = workload_policy_controllers(SESSIONS_URI)


@pytest.fixture
async def sessions_url(gateway_service: DispatcherProcess, environment: EnvironmentCluster) -> AsyncIterator[str]:
    service = gateway_service.environment_service
    async with workload_cli_origin(
        ca=service.ca,
        ca_file=service.ca_file,
        workload_uri=environment.environment_runtime_identity_uri,
        target=gateway_service.target,
        server_uri=SESSION_DISPATCHER_URI,
        service_prefix="/agentplane.runner_gateway.dispatcher.SessionDispatcherService/",
    ) as origin:
        yield origin


async def test_workload_session_binding(
    sessions_url: str, environment: EnvironmentCluster, dispatcher: SessionDispatcherClient, tmp_path: Path
) -> None:
    binary = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/cli/cmd/agentplane_/agentplane"

    async def cli(*args: str, denied: bool = False) -> dict[str, Any]:
        proc = await asyncio.create_subprocess_exec(
            binary,
            "--json",
            *args,
            env=rpc_services_env(
                {
                    "sessions": (
                        session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"],
                        sessions_url,
                    )
                }
            ),
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
        )
        output, _ = await proc.communicate()
        assert (proc.returncode != 0) == denied, output
        result = json.loads(output)
        assert isinstance(result, dict)
        return result

    identity = environment.execution_identity
    spec = session_pb2.SessionSpec(
        placement=session_pb2.SessionPlacement(
            environment_hosted=session_pb2.EnvironmentHostedPlacement(harness=session_pb2.HARNESS_CODEX)
        ),
        model="test-model",
        cwd=str(tmp_path),
        reasoning_effort="low",
    )
    session_id = str(uuid4())
    create = (
        "session-dispatcher",
        "create",
        session_id,
        "--environment-uid",
        environment.uid,
        "--identity-uid",
        identity.uid,
        "--spec",
        MessageToJson(spec),
    )
    refused = await cli(*create, denied=True)
    assert refused["error"]["code"] == "PERMISSION_DENIED", refused
    assert refused["error"]["source"] == "grpc"

    async with environment.policy_controller.client(POLICY_MANAGER_URI) as manager:
        created_set = await manager.create_policy_set(
            "bind",
            {
                "grants": [
                    {"session": {"operations": ["OPERATION_CREATE"], "targetIdentity": {"uid": identity.uid}}},
                    {
                        "environment": {
                            "operations": ["OPERATION_BIND_SESSION"],
                            "environments": [
                                {"environment": {"uid": environment.uid}, "boundIdentity": {"self": True}}
                            ],
                        }
                    },
                ]
            },
        )
        binding = await manager.create_policy_binding(
            "bind",
            {"subject": {"identity": {"uid": identity.uid}}, "policySetRefs": [{"uid": created_set.identity.uid}]},
        )
        await manager.wait_for_binding("bind", "EnvironmentReady", timeout_s=15, poll_s=0.1)
        created = await cli(*create)
        assert created["sessionId"] == session_id
        retained = await dispatcher.get_session(session_id)
        assert retained.identity == identity
        spec.placement.environment_hosted.environment_uid = environment.uid
        assert retained.placement == spec.placement
        assert created["placement"] == MessageToDict(spec.placement)
        assert created["identity"] == MessageToDict(identity)
        await manager.delete_policy_binding(record_uid=binding.identity.uid)

    # A fresh creation is denied again, but replay returns the original receipt.
    other_id = str(uuid4())
    denied = await cli("session-dispatcher", "create", other_id, *create[3:], denied=True)
    assert denied["error"]["code"] == "PERMISSION_DENIED", denied
    recovered = await cli(*create)
    # Pinning the same UID in the spec recovers the receipt without discovery.
    pinned = ("session-dispatcher", "create", session_id, "--identity-uid", identity.uid, "--spec")
    by_spec = await cli(*pinned, MessageToJson(spec))
    for field in ("sessionId", "identity", "placement", "createdAt"):
        assert recovered[field] == by_spec[field] == created[field]
    spec.placement.environment_hosted.environment_uid = str(uuid4())
    conflict = await cli(*pinned, MessageToJson(spec), denied=True)
    assert conflict["error"]["code"] == "ALREADY_EXISTS", conflict
    listed = await cli("rpc", "sessions", "ListSessions", '{"limit":50}')
    assert not any(row["sessionId"] == other_id for row in listed["sessions"])
    (existing,) = [row for row in listed["sessions"] if row["sessionId"] == session_id]
    assert existing["identity"] == created["identity"]


if __name__ == "__main__":
    pytest_bazel.main()
