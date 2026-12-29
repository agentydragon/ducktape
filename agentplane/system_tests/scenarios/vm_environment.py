"""Real VM harness turns against the test guest."""

from __future__ import annotations

import re

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.native_platform import NativePlatformClients
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.scenarios import runner_identity
from agentplane.system_tests.vm import block_storage
from agentplane.system_tests.vm.configuration import SUPERVISION_TEMPLATE
from agentplane.system_tests.vm.guest_logs import check_boot, systemd_supervision_passed
from agentplane.system_tests.vm.host_qemu import observe_active_turn
from agentplane.system_tests.vm.supervision import session_setup_is_supervised
from agentplane.testing.retry import exception_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

PING = "Run a shell command, then say exactly PING."
_COMMAND_SLICE = "/agentplane.slice/agentplane-commands.slice/"
VM_SUPERVISION_PROBE = r"""set -eu
printf 'VM_UID %s\n' "$(id -u)"
printf 'VM_PID1 %s\n' "$(cat /proc/1/comm)"
printf 'VM_CGROUP %s\n' "$(awk -F: '$1 == 0 {print $3}' /proc/self/cgroup)"
if systemctl_output=$(/usr/bin/systemctl --no-ask-password restart agentplane-cgroup-observer.service 2>&1); then
    echo VM_SYSTEMCTL_UNEXPECTED_SUCCESS
    exit 23
fi
printf 'VM_SYSTEMCTL_OUTPUT %s\n' "$systemctl_output"
"""


def _assert_native_service_cgroup(cgroup: str, slice_name: str) -> None:
    prefix = f"/agentplane.slice/{slice_name}/agentplane-native-"
    assert cgroup.startswith(prefix), cgroup
    unit = cgroup.rsplit("/", 1)[-1]
    assert re.fullmatch(
        r"agentplane-native-.+-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.service", unit
    ), cgroup


async def vm_environment_turn(
    cluster: Cluster,
    platform: NativePlatformClients,
    environments: Environments,
    harness: session_pb2.Harness,
    model_id: str,
    scripted: ScriptedUpstream,
    template: str | None,
) -> str:
    """Launch from `template`, or from a spec when there is none."""
    name = f"systest-vm-{harness}"
    if template is not None:
        view = await environments(name, template=template)
    else:
        spec = await platform.environment.create_spec(
            environment_service_pb2.EnvironmentSpec(kubernetes_vm=environment_service_pb2.KubernetesVm()),
            workspace_storage_class=block_storage.STORAGE_CLASS,
            workspace_bytes=block_storage.CLAIM_CAPACITY_BYTES,
        )
        view = await environments(name, spec=spec)
    assert view.kubernetes_diagnostics.HasField("pod")
    identity = await runner_identity.check_vm_runner_certificate(cluster, view)
    if template == SUPERVISION_TEMPLATE:
        async for attempt in exception_attempts(timeout=10, interval=0.1):
            with attempt:
                check_boot()
                assert systemd_supervision_passed(view.kubernetes_diagnostics.pod.uid), (
                    "Missing this VM's supervisor check receipt"
                )
    model = scripted.model(view.uid, harness)
    execution_identity = await environment_identity(cluster, view)
    session = await session_setup_is_supervised(platform, view.name, view.uid, execution_identity, harness, model_id)
    with (
        tracer.start_as_current_span("system_test.turn"),
        observe_active_turn(undeclared_outputs_dir() / "vm-artifacts", view.name, view.uid),
    ):
        turn, _ = await drive_scripted_turn(
            session,
            model=model,
            command_id=f"vm-{view.uid}",
            prompt=PING,
            shell_command=VM_SUPERVISION_PROBE,
            shell_call_id="vm-supervision",
            response="PING",
        )
        await session.assert_completed_summary()
    assert len(turn.tool_outputs) == 1, turn.transcript
    output_text = turn.tool_outputs[0]
    assert "VM_UID 107" in output_text, turn.transcript
    assert "VM_PID1 systemd" in output_text, turn.transcript
    (cgroup_line,) = [line for line in output_text.splitlines() if line.startswith("VM_CGROUP ")]
    cgroup = cgroup_line.removeprefix("VM_CGROUP ")
    if harness == session_pb2.HARNESS_CODEX:
        assert cgroup.startswith(_COMMAND_SLICE), cgroup
    else:
        _assert_native_service_cgroup(cgroup, "agentplane-workloads.slice")
    assert "VM_SYSTEMCTL_UNEXPECTED_SUCCESS" not in output_text, turn.transcript
    systemctl_denial = re.search(
        r"authentication|authorization|not authorized|access denied", output_text, re.IGNORECASE
    )
    assert systemctl_denial is not None, turn.transcript
    assert "PING" in turn.answer, turn.transcript
    rules_command = "agentplane --json egress rules"
    rules_turn = await model.run_shell(session.run, rules_command)
    assert rules_turn.shell_json(rules_command).get("identity") == {
        "name": execution_identity.name,
        "uid": execution_identity.uid,
    }, rules_turn.transcript
    platform_turn = await model.run_shell(
        session.run,
        "agentplane notifications subscriptions --limit 1 >/dev/null && echo NOTIFICATIONS_GRPC_OK && "
        "agentplane rpc sessions ListSessions '{\"limit\":1}' >/dev/null && echo SESSIONS_GRPC_OK && "
        "agentplane rpc environments ListEnvironments '{\"limit\":1}' >/dev/null && echo ENVIRONMENTS_GRPC_OK",
    )
    platform_output = platform_turn.tool_outputs[-1]
    assert "NOTIFICATIONS_GRPC_OK" in platform_output, platform_turn.transcript
    assert "SESSIONS_GRPC_OK" in platform_output, platform_turn.transcript
    assert "ENVIRONMENTS_GRPC_OK" in platform_output, platform_turn.transcript
    await runner_identity.assert_vm_runner_identity_unchanged(cluster, view.kubernetes_diagnostics.pod.name, identity)
    uid = view.uid
    assert isinstance(uid, str)
    assert uid
    return uid


# gazelle:include_dep @pypi//protobuf
