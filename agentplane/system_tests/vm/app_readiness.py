"""KubeVirt readiness checks for App-backed Environment launches."""

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.system_tests.driver.app_environment import EnvironmentNotReadyError
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.vm import boot_rcu, launcher_topology
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf


async def check_launcher(cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor) -> None:
    await launcher_topology.assert_admitted_launcher_topology(
        cluster, view.name, view.uid, view.kubernetes_diagnostics.pod
    )


def capture_failure(
    cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor, error: EnvironmentNotReadyError
) -> None:
    try:
        path = boot_rcu.capture_readiness_failure(
            view, undeclared_outputs_dir() / "vm-artifacts", namespace=cluster.namespace
        )
        error.add_note(f"Passive host QEMU readiness snapshot: {path}")
    except Exception as diagnostic_error:
        error.add_note(f"Passive host QEMU readiness snapshot failed: {diagnostic_error!r}")
