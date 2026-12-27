"""The production Runtime client routes through the authenticated Environments proxy."""

import pytest
import pytest_bazel

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.grpc.calls import ServiceError
from agentplane.proto.identity_pb2 import SandboxDestination

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/controlplane/session_dispatcher:runner_client_fixtures
pytest_plugins = ("agentplane.controlplane.session_dispatcher.runner_client_fixtures",)


async def test_runner_client_routes_with_complete_sandbox_identity(
    sandbox: EnvironmentCluster, sandbox_control: EnvironmentControlClient, runner: RunningRunner
) -> None:
    assert await sandbox_control.list_sessions(sandbox.destination) == []

    assert await sandbox_control.list_sessions(sandbox.destination, expected_incarnation_uid=sandbox.pod_uid) == []
    with pytest.raises(ServiceError) as wrong_workload:
        await sandbox_control.list_sessions(sandbox.destination, expected_incarnation_uid="previous-workload")
    assert wrong_workload.value.code.name == "ABORTED"

    stale = SandboxDestination()
    stale.CopyFrom(sandbox.destination)
    stale.target.uid = "stale-sandbox-incarnation"
    with pytest.raises(ServiceError) as rejected:
        await sandbox_control.list_sessions(stale)
    assert rejected.value.code.name == "UNAVAILABLE"


if __name__ == "__main__":
    pytest_bazel.main()
