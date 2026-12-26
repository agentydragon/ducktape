"""Render a disposable, single-member KVM worker canary from an immutable image digest."""

from __future__ import annotations

import argparse
import re
import tempfile
from pathlib import Path

import yaml
from cdk8s import App

from cluster.cdk8s import buildbuddy_kvm_worker

WORKER = "buildbuddy-kvm-worker"
NAME = f"{WORKER}-nixos-spike"
POOL = "kvm-vm-nixos-spike"
IMAGE_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._:/-]+@sha256:[0-9a-f]{64}$")


def render(image: str, executor_config: str | None = None) -> str:
    if not IMAGE_RE.fullmatch(image):
        raise ValueError("--image must be a full OCI reference pinned by sha256 digest")
    with tempfile.TemporaryDirectory() as outdir:
        worker = buildbuddy_kvm_worker.chart(App(outdir=outdir)).to_json()
    resources = [doc for doc in worker if doc["metadata"]["name"] == WORKER]
    [config_map] = [doc for doc in resources if doc["kind"] == "ConfigMap"]
    [pool] = [doc for doc in resources if doc["kind"] == "VirtualMachinePool"]
    if executor_config is None:
        executor_config = config_map["data"]["executor.yaml"]
    if "${BUILDBUDDY_API_KEY}" not in executor_config:
        raise ValueError("executor.yaml must get its API key from runtime substitution")
    if "kvm-vm" in executor_config:
        raise ValueError("executor.yaml must not set the production pool")

    metadata = {"name": NAME, "namespace": "buildbuddy-executor"}
    config_map["metadata"] = metadata
    config_map["data"]["executor.yaml"] = executor_config
    config_map["data"]["pool"] = POOL + "\n"

    # Keep production selectors, VM names and generated work PVCs out of the canary.
    labels = {"app.kubernetes.io/name": NAME}
    pool["metadata"] = {**metadata, "labels": labels}
    spec = pool["spec"]
    spec["replicas"] = 0
    spec["selector"] = {"matchLabels": labels.copy()}
    vm = spec["virtualMachineTemplate"]
    vm["metadata"]["labels"] = labels.copy()
    template = vm["spec"]["template"]
    template["metadata"]["labels"] = labels.copy()
    guest = template["spec"]
    guest["nodeSelector"] = {"topology.kubernetes.io/region": "hil"}

    [work] = vm["spec"]["dataVolumeTemplates"]
    work["metadata"]["name"] = f"{NAME}-work"
    work["spec"]["storage"]["resources"]["requests"]["storage"] = "80Gi"
    volumes = guest["volumes"]
    [disk] = [v["containerDisk"] for v in volumes if "containerDisk" in v]
    [data] = [v["dataVolume"] for v in volumes if "dataVolume" in v]
    [config] = [v["configMap"] for v in volumes if "configMap" in v]
    disk["image"] = image
    data["name"] = work["metadata"]["name"]
    config["name"] = NAME

    network = yaml.safe_load_all(Path(__file__).with_name("canary.yaml").read_text())
    return yaml.safe_dump_all([config_map, pool, *network], sort_keys=False, explicit_start=True)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", required=True, help="ContainerDisk reference pinned by @sha256 digest")
    parser.add_argument("--executor-config", type=Path, help="Override the production worker's executor.yaml")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    args.output.write_text(render(args.image, args.executor_config.read_text() if args.executor_config else None))


if __name__ == "__main__":
    main()
