"""Boot one real CI test guest and exercise its ordinary ACPI shutdown path."""

import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict
from opentelemetry import trace

from agentplane.app.testing.client import Client
from agentplane.system_tests.driver.app_environment import environment_scope
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.vm import app_readiness, host_qemu
from agentplane.system_tests.vm.configuration import VM
from agentplane.system_tests.vm.shutdown_diagnostic import write_progress
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests/vm:pytest_plugin
# gazelle:include_dep //agentplane/system_tests:app_fixtures
pytest_plugins = ("agentplane.system_tests.vm.pytest_plugin", "agentplane.system_tests.app_fixtures")

pytestmark = pytest.mark.vm_environments


@pytest.mark.timeout(600)
async def test_one_guest_receives_acpi_and_powers_down(
    cluster: Cluster, client: Client, phase_tracer: trace.Tracer
) -> None:
    output_dir = undeclared_outputs_dir()
    write_progress(output_dir, "started")
    async with environment_scope(cluster, client, phase_tracer, vm=app_readiness) as create:
        environment = await create("vm-shutdown-diagnostic", backend=VM)
        write_progress(output_dir, "guest_ready", environment_uid=environment.uid)
        if host_qemu.virtiofsd_timeline_enabled():
            if not environment.kubernetes_diagnostics.HasField("pod"):
                raise AssertionError("Ready VM Environment did not project its launcher Pod identity")
            pod = environment.kubernetes_diagnostics.pod
            if pod.uid != environment.observed_state.runtime_incarnation_uid:
                raise AssertionError(
                    "projected launcher Pod UID does not match observed runtime incarnation UID: "
                    f"pod={pod.uid!r} runtime={environment.observed_state.runtime_incarnation_uid!r}"
                )
            if pod.namespace != cluster.namespace or pod.deleting:
                raise AssertionError(
                    "projected launcher Pod is outside the test namespace or already deleting: "
                    f"namespace={pod.namespace!r} deleting={pod.deleting}"
                )
            # environment_scope already verified this exact projected Pod UID and its live VMI owner
            # through assert_admitted_launcher_topology before returning from create().
            # Collector failures are retained as diagnostics but do not alter guest behavior.
            pod_status = MessageToDict(pod.status) if pod.HasField("status") else {}
            host_qemu.record_virtiofsd_ready_baseline(
                output_dir / "vm-artifacts",
                pod.namespace,
                pod.name,
                pod.uid,
                host_qemu.virtiofs_container_names_by_id(pod_status),
            )

    write_progress(output_dir, "guest_deleted", environment_uid=environment.uid)


if __name__ == "__main__":
    pytest_bazel.main()
