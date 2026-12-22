"""Canary qualification must never join the production pool or reuse its work PVC."""

import pytest_bazel
import yaml

from devinfra.buildbuddy.kvm.x.nixos_worker_qualification.render import render


def test_canary_isolation() -> None:
    image = "registry.example/worker@sha256:" + "a" * 64
    docs = list(yaml.safe_load_all(render(image)))
    assert len(docs) == 4
    resources = {doc["kind"]: doc for doc in docs}
    config = resources["ConfigMap"]
    pool = resources["VirtualMachinePool"]
    policy = resources["CiliumNetworkPolicy"]
    service = resources["Service"]
    name = "buildbuddy-kvm-worker-nixos-spike"
    assert config["metadata"]["name"] == pool["metadata"]["name"] == policy["metadata"]["name"] == name
    assert service["metadata"]["name"] == f"{name}-metrics"
    assert config["data"]["pool"].strip() == "kvm-vm-nixos-spike"
    spec = pool["spec"]
    assert spec["replicas"] == 0
    vm = spec["virtualMachineTemplate"]
    template = vm["spec"]["template"]
    labels = template["metadata"]["labels"]
    assert labels == vm["metadata"]["labels"] == spec["selector"]["matchLabels"] == {"app.kubernetes.io/name": name}
    assert labels == pool["metadata"]["labels"] == service["metadata"]["labels"]
    assert labels == policy["spec"]["endpointSelector"]["matchLabels"] == service["spec"]["selector"]

    volumes = {v["name"]: v for v in template["spec"]["volumes"]}
    assert volumes["rootdisk"]["containerDisk"]["image"] == image
    assert volumes["worker-config"]["configMap"]["name"] == name
    [work] = vm["spec"]["dataVolumeTemplates"]
    assert work["metadata"]["name"] == volumes["work"]["dataVolume"]["name"] == f"{name}-work"


if __name__ == "__main__":
    pytest_bazel.main()
