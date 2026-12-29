"""The guest config the VM template carries."""

from __future__ import annotations

import json
from dataclasses import replace
from typing import Any, cast

import pytest
import pytest_bazel
from google.protobuf import duration_pb2, json_format
from python.runfiles import Runfiles

from agentplane.controlplane.environments.runtimeconfig.model_catalog import WORKSPACE_ROOT
from agentplane.env import config_pb2
from cluster.cdk8s import piraeus_storage
from cluster.cdk8s.agentplane import environment_guest, environment_vm, guest_contract, staging
from cluster.cdk8s.agentplane.codex_config import PRODUCTION_CONFIG
from cluster.cdk8s.testing.manifests import find_resource


@pytest.fixture(scope="module")
def vm_spec(staging_manifests: list[dict[str, Any]]) -> dict[str, Any]:
    return cast(
        dict[str, Any],
        find_resource(staging_manifests, "EnvironmentTemplate", environment_vm.NAME)["spec"]["forProvider"],
    )


@pytest.fixture(scope="module")
def guest_config(staging_manifests: list[dict[str, Any]]) -> dict[str, Any]:
    return find_resource(staging_manifests, "ConfigMap", f"{environment_vm.NAME}-config")


@pytest.fixture(scope="module")
def runtime(guest_config: dict[str, Any]) -> dict[str, Any]:
    runtime_config = guest_contract.KUBEVIRT["files"]["runtime_config"]
    return cast(dict[str, Any], json.loads(guest_config["data"][runtime_config]))


@pytest.fixture(scope="module")
def runtime_service_unit(runfiles: Runfiles) -> dict[str, str]:
    contents = (
        runfiles.root() / "ducktape/agentplane/env/images/systemd/agentplane-environment-runtime.service"
    ).read_text(encoding="utf-8")
    return {
        key: value
        for line in contents.splitlines()
        if "=" in line and not line.startswith("#")
        for key, value in [line.split("=", maxsplit=1)]
    }


def test_executor_selects_native_implementation(runtime: dict[str, Any]) -> None:
    environment = runtime["environment"]
    executor = environment["executor"]
    assert executor["implementation"] == "native"
    assert executor["shell"] == {"name": "bash", "path": "/run/current-system/sw/bin/bash"}
    assert executor["owner"] == {"systemd": {}}
    assert executor["placement"] == "systemd"
    assert (
        json_format.ParseDict(environment["resources"]["executor_workload"], config_pb2.ResourceLimits())
        == staging.STAGING_VM_RESOURCES.executor_workload
    )


def test_default_runtime_settings(runtime: dict[str, Any]) -> None:
    config = json_format.ParseDict(runtime, config_pb2.Configuration())
    assert config.harness_environment.values["HOME"] == "/state/home"
    assert not config.HasField("session_reconcile_concurrency")
    assert not config.environment.executor.HasField("transport")
    assert not config.HasField("deadlines")
    assert not config.HasField("codex_readiness")
    assert config.environment.supervision == "systemd"
    assert config.environment.HasField("console_autologin")
    assert config.environment.console_autologin is False


def test_runtime_overrides_reach_the_vm_guest() -> None:
    executor = config_pb2.Executor()
    assert staging.ENV.vm_executor is not None
    executor.CopyFrom(staging.ENV.vm_executor)
    transport = config_pb2.ExecutorTransport(
        native_send_timeout=duration_pb2.Duration(seconds=3),
        codex_send_timeout=duration_pb2.Duration(seconds=6),
        codex_dial_timeout=duration_pb2.Duration(seconds=9),
        codex_notification_queue_capacity=7,
    )
    executor.transport.CopyFrom(transport)
    deadlines = config_pb2.RuntimeDeadlines(
        session_startup=duration_pb2.Duration(seconds=110),
        command_startup=duration_pb2.Duration(seconds=40),
        command_message=duration_pb2.Duration(nanos=250_000_000),
        command_fence=duration_pb2.Duration(seconds=150),
        session_watch_write_timeout=duration_pb2.Duration(seconds=7),
    )
    readiness = config_pb2.CodexReadiness(
        exec_server_ready_timeout=duration_pb2.Duration(seconds=60),
        exec_server_probe_timeout=duration_pb2.Duration(seconds=5),
        exec_server_dependency_timeout=duration_pb2.Duration(seconds=120),
    )
    data = environment_guest.guest_config_data(
        replace(staging.ENV, vm_console_autologin=True, runtime_deadlines=deadlines, vm_executor=executor),
        session_reconcile_concurrency=2048,
        codex_readiness=readiness,
        codex_config_values=PRODUCTION_CONFIG,
    )
    config = json_format.Parse(data[guest_contract.KUBEVIRT["files"]["runtime_config"]], config_pb2.Configuration())
    assert config.environment.supervision == "systemd"
    assert config.environment.console_autologin is True
    assert config.session_reconcile_concurrency == 2048
    assert config.environment.executor.transport == transport
    assert config.deadlines == deadlines
    assert config.codex_readiness == readiness
    assert config.environment.block_devices == [guest_contract.KUBEVIRT["disks"]["workspace"]["device"]]


def test_vm_size_and_environment_runtime_configuration_share_resource_policy(
    vm_spec: dict[str, Any], runtime: dict[str, Any]
) -> None:
    config = runtime["environment"]
    vm = vm_spec["vm"]
    domain = vm["template"]["spec"]["domain"]

    assert domain["cpu"]["cores"] == config["resources"]["guest_vcpu_count"]
    memory = domain["resources"]["requests"]["memory"]
    assert int(memory.removesuffix("Mi")) * 1024 * 1024 == config["resources"]["guest_memory_bytes"]


def test_vm_workspace_is_a_controller_attached_block_filesystem(vm_spec: dict[str, Any]) -> None:
    vm = vm_spec["vm"]
    disks = vm["template"]["spec"]["domain"]["devices"]["disks"]
    workspace = guest_contract.KUBEVIRT["disks"]["workspace"]
    assert any(
        disk["name"] == workspace["volume_name"]
        and disk["disk"]["bus"] == "virtio"
        and disk["serial"] == workspace["serial"]
        for disk in disks
    )
    volumes = vm["template"]["spec"]["volumes"]
    assert workspace["volume_name"] not in {volume["name"] for volume in volumes}
    assert "dataVolumeTemplates" not in vm


def test_staging_puts_both_vm_claims_on_the_single_copy_local_class_and_keeps_pod_storage(
    staging_manifests: list[dict[str, Any]],
) -> None:
    vm_template = find_resource(staging_manifests, "EnvironmentTemplate", environment_vm.NAME)["spec"]["forProvider"]
    vm_state = vm_template["stateVolume"]
    vm_workspace = vm_template["workspaceVolume"]
    assert vm_state["layout"] == {"type": "DirectoryTree"}
    assert vm_state["claim"]["volumeMode"] == "Filesystem"
    assert vm_workspace["claim"]["volumeMode"] == "Block"
    assert vm_workspace["layout"] == {"type": "BlockFilesystem", "filesystem": "ext4"}
    assert vm_state["claim"]["storageClassName"] == vm_workspace["claim"]["storageClassName"]
    assert vm_state["claim"]["storageClassName"] == piraeus_storage.SSD_LOCAL
    assert vm_state["claim"]["storageClassName"] == staging.ENV.vm_storage_class

    pod_template = find_resource(staging_manifests, "EnvironmentTemplate", staging.POD_TEMPLATE)["spec"]["forProvider"]
    assert pod_template["stateVolume"]["claim"]["storageClassName"] != vm_state["claim"]["storageClassName"]
    assert pod_template["workspaceVolume"]["layout"] == {"type": "DirectoryTree"}


def test_vm_storage_class_requires_vm_environments() -> None:
    with pytest.raises(ValueError, match="vm_storage_class requires vm_environments"):
        replace(staging.ENV, vm_environments=False, vm_storage_class="example-storage")


def test_vm_template_renders_mtls_server_listener(vm_spec: dict[str, Any], runtime: dict[str, Any]) -> None:

    assert "mtls" in runtime["control"]["security"]
    interface = vm_spec["vm"]["template"]["spec"]["domain"]["devices"]["interfaces"][0]
    listener_port = int(runtime["control"]["listen_address"].rsplit(":", 1)[1])
    assert {"port": listener_port} in interface["ports"]


def test_vm_template_matches_the_guest_disk_and_runtime_file_contract(
    runtime_service_unit: dict[str, str], guest_config: dict[str, Any], runtime: dict[str, Any], vm_spec: dict[str, Any]
) -> None:
    contract = guest_contract.KUBEVIRT
    config_map = guest_config["data"]
    vm = vm_spec["vm"]
    domain = vm["template"]["spec"]["domain"]

    disk_names_by_serial = {disk["serial"]: disk["name"] for disk in domain["devices"]["disks"] if "serial" in disk}
    for disk_name in ("runtime", "config", "egress_trust", "workspace"):
        disk = contract["disks"][disk_name]
        assert disk_names_by_serial[disk["serial"]] == disk["volume_name"]
    volumes_by_name = {volume["name"]: volume for volume in vm["template"]["spec"]["volumes"]}
    assert (
        volumes_by_name[contract["disks"]["config"]["volume_name"]]["configMap"]["name"]
        == guest_config["metadata"]["name"]
    )

    assert runtime["state_dir"] == contract["state"]["mount"]
    assert "runtime_dir" not in runtime
    assert "runtimeVolume" not in vm_spec
    assert runtime["workspace_root"] == WORKSPACE_ROOT
    assert contract["disks"]["workspace"]["mount"] == WORKSPACE_ROOT
    assert runtime["control"]["security"]["mtls"]["cert_file"] == (
        f"{contract['environment_runtime_tls']['runtime_path']}/tls.crt"
    )
    assert runtime["control"]["security"]["mtls"]["key_file"] == (
        f"{contract['environment_runtime_tls']['runtime_path']}/tls.key"
    )
    assert runtime["control"]["security"]["mtls"]["ca_file"] == (
        f"{contract['environment_runtime_trust']['mount']}/{contract['environment_runtime_trust']['key']}"
    )
    workload_trust = contract["environment_runtime_workload_trust"]
    assert runtime["control"]["security"]["mtls"]["client_ca_file"] == (
        f"{workload_trust['mount']}/{workload_trust['key']}"
    )
    assert runtime["harness_environment"]["values"]["PATH"].endswith(f"{contract['disks']['runtime']['mount']}/bin")
    assert runtime["environment"]["block_devices"] == [contract["disks"]["workspace"]["device"]]
    assert contract["files"]["runtime_config"] in config_map
    assert contract["files"]["runtime_environment"] in config_map
    assert "kubeconfig" not in config_map
    assert "KUBECONFIG" not in runtime["harness_environment"]["values"]

    config_mount = contract["disks"]["config"]["mount"]
    launch_mount = contract["disks"]["launch"]["mount"]
    runtime_mount = contract["disks"]["runtime"]["mount"]
    assert runtime_service_unit["EnvironmentFile"] == f"{config_mount}/{contract['files']['runtime_environment']}"
    # The guest reads the binary Sandbox launch file directly.
    assert contract["files"]["launch"] == "launch.pb"
    assert runtime_service_unit["ExecStart"] == (
        f"{runtime_mount}/bin/agentplane-environment-runtime"
        f" --config {config_mount}/{contract['files']['runtime_config']}"
        f" --launch-file {launch_mount}/launch.pb"
    )
    assert "/runtime" not in runtime_service_unit["ReadWritePaths"].split()
    assert set(runtime_service_unit["RequiresMountsFor"].split()) == {
        contract["state"]["mount"],
        contract["disks"]["workspace"]["mount"],
        runtime_mount,
        config_mount,
        launch_mount,
        contract["disks"]["egress_trust"]["mount"],
        contract["environment_runtime_tls"]["private_mount"],
        contract["environment_runtime_trust"]["mount"],
        contract["environment_runtime_workload_trust"]["mount"],
    }


if __name__ == "__main__":
    pytest_bazel.main()
