"""KubeVirt and Kyverno release transforms for system-test clusters."""

from typing import Any

KYVERNO_ADMISSION = "kyverno-admission-controller"


def kubevirt_operator(objects: list[dict[str, Any]]) -> list[dict[str, Any]]:
    for doc in objects:
        if doc["kind"] == "Deployment" and doc["metadata"]["name"] == "virt-operator":
            doc["spec"]["replicas"] = 1
    return objects


def kubevirt(*, use_emulation: bool, host_disk: bool) -> dict[str, Any]:
    gates = ["EnableVirtioFsStorageVolumes"]
    if host_disk:
        gates.append("HostDisk")  # Local guest root in vm/guest_root.py.
    return {
        "apiVersion": "kubevirt.io/v1",
        "kind": "KubeVirt",
        "metadata": {"name": "kubevirt", "namespace": "kubevirt"},
        "spec": {
            "imagePullPolicy": "IfNotPresent",
            "infra": {"replicas": 1},
            "configuration": {"developerConfiguration": {"useEmulation": use_emulation, "featureGates": gates}},
        },
    }


def kyverno(objects: list[dict[str, Any]], *, cleanup: bool) -> list[dict[str, Any]]:
    """Keep the selected controllers; the upstream image proxy is outside our registry mirrors."""
    controllers = {KYVERNO_ADMISSION}
    if cleanup:
        controllers.add("kyverno-cleanup-controller")
    objects = [doc for doc in objects if doc["kind"] != "Deployment" or doc["metadata"]["name"] in controllers]
    for doc in objects:
        if doc["kind"] == "Deployment":
            pod = doc["spec"]["template"]["spec"]
            for container in pod.get("initContainers", []) + pod["containers"]:
                container["image"] = container["image"].replace("reg.kyverno.io/", "ghcr.io/", 1)
    return objects
