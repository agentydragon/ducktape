from typing import Any
from unittest.mock import Mock

import pytest
import pytest_bazel
from kubernetes import client, config

from devinfra.x.firecracker.manager.config import StorageConfig
from devinfra.x.firecracker.manager.k8s_client import ROOTFS_DEVICE_PATH, SNAPSHOT_MOUNT, WORK_MOUNT, K8sVMClient


@pytest.mark.parametrize("restored", [False, True])
def test_vm_pod_and_pvc_wire_format(monkeypatch: pytest.MonkeyPatch, restored: bool) -> None:
    api_client = client.ApiClient()
    core = Mock(spec=client.CoreV1Api)
    monkeypatch.setattr(config, "load_incluster_config", lambda: None)
    monkeypatch.setattr(client, "CoreV1Api", lambda: core)
    manager = K8sVMClient(
        StorageConfig(
            block_storage_class="block",
            fs_storage_class="filesystem",
            rootfs_size="8Gi",
            work_size="1Gi",
            snapshot_size="4Gi",
        )
    )
    if restored:
        vm = manager.create_restored_vm(
            vm_image="example/vm",
            source_rootfs_pvc="base",
            snapshot_name="saved",
            cpus=2,
            mem_mib=1024,
            node_selector={"pool": "kvm"},
        )
    else:
        vm = manager.create_vm(
            vm_image="example/vm", base_rootfs_pvc="base", cpus=2, mem_mib=1024, node_selector={"pool": "kvm"}
        )

    pod: dict[str, Any] = api_client.sanitize_for_serialization(core.create_namespaced_pod.call_args.kwargs["body"])
    assert pod["apiVersion"] == "v1"
    assert pod["kind"] == "Pod"
    assert pod["metadata"]["name"] == vm.pod_name
    assert pod["spec"]["nodeSelector"] == {"pool": "kvm"}
    assert pod["spec"]["terminationGracePeriodSeconds"] == 10
    [container] = pod["spec"]["containers"]
    assert container["volumeDevices"] == [{"name": "rootfs", "devicePath": ROOTFS_DEVICE_PATH}]
    assert container["resources"]["limits"] == {"cpu": "2", "memory": "1024Mi", "devic.es/kvm": "1"}
    mounts: list[dict[str, str | bool]] = [{"name": "work", "mountPath": WORK_MOUNT}]
    if restored:
        mounts.append({"name": "snapshot", "mountPath": SNAPSHOT_MOUNT, "readOnly": True})
        assert pod["spec"]["volumes"][-1]["persistentVolumeClaim"] == {
            "claimName": f"firecracker-snap-{vm.id}",
            "readOnly": True,
        }
    assert container["volumeMounts"] == mounts

    claims: list[dict[str, Any]] = [
        api_client.sanitize_for_serialization(call.kwargs["body"])
        for call in core.create_namespaced_persistent_volume_claim.call_args_list
    ]
    assert len(claims) == (3 if restored else 2)
    rootfs = claims[0]
    assert rootfs["kind"] == "PersistentVolumeClaim"
    assert rootfs["spec"] == {
        "volumeMode": "Block",
        "storageClassName": "block",
        "accessModes": ["ReadWriteOnce"],
        "resources": {"requests": {"storage": "8Gi"}},
        "dataSource": {"kind": "PersistentVolumeClaim", "name": "base"},
    }
    if restored:
        assert claims[1]["spec"]["dataSource"] == {
            "kind": "PersistentVolumeClaim",
            "name": "firecracker-snapshot-saved",
        }
    assert "dataSource" not in claims[-1]["spec"]


if __name__ == "__main__":
    pytest_bazel.main()
