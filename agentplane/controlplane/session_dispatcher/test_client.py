"""The production Runtime client routes through the authenticated Environments proxy."""

import pytest
import pytest_bazel

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.grpc.calls import ServiceError
from agentplane.proto.identity_pb2 import EnvironmentDestination

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/controlplane/session_dispatcher:runner_client_fixtures
pytest_plugins = ("agentplane.controlplane.session_dispatcher.runner_client_fixtures",)


async def test_runner_client_routes_with_complete_environment_identity(
    environment: EnvironmentCluster, environment_control: EnvironmentControlClient, runner: RunningRunner
) -> None:
    assert await environment_control.list_sessions(environment.destination) == []

    assert (
        await environment_control.list_sessions(environment.destination, expected_incarnation_uid=environment.pod_uid)
        == []
    )
    with pytest.raises(ServiceError) as wrong_workload:
        await environment_control.list_sessions(environment.destination, expected_incarnation_uid="previous-workload")
    assert wrong_workload.value.code.name == "ABORTED"

    stale = EnvironmentDestination()
    stale.CopyFrom(environment.destination)
    stale.target.uid = "stale-environment-incarnation"
    with pytest.raises(ServiceError) as rejected:
        await environment_control.list_sessions(stale)
    assert rejected.value.code.name == "UNAVAILABLE"


if __name__ == "__main__":
    pytest_bazel.main()
