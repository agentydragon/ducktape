"""Validate the rendered node and journal ConfigMaps with Alloy's own component schemas."""

from contextlib import closing
from pathlib import Path

import docker
import pytest_bazel
from cdk8s import App

from cluster.cdk8s.monitoring import alloy
from devinfra.oci.oci import load_oci_image
from third_party.containers import alloy_config


def test_alloy_configs(tmp_path: Path, scratch_app: App) -> None:
    configs = {
        key: contents
        for manifest in alloy.chart(scratch_app).to_json()
        if manifest["kind"] == "ConfigMap"
        for key, contents in manifest["data"].items()
    }
    assert 'prometheus.exporter.blackbox "ovh_dns"' in configs["node.alloy"]
    image = load_oci_image(alloy_config.LAYOUT_RLOCATION)
    with closing(docker.from_env()) as client:
        for key in ("node.alloy", "journal.alloy"):
            config = tmp_path / key
            config.write_text(configs[key])
            client.containers.run(
                image,
                ["validate", "/etc/alloy/config.alloy"],
                volumes={str(config): {"bind": "/etc/alloy/config.alloy", "mode": "ro"}},
                environment={
                    "NODE_NAME": "test-node",
                    "MIMIR_PUSH_URL": "http://mimir.example.invalid/api/v1/push",
                    "LOKI_PUSH_URL": "http://loki.example.invalid/loki/api/v1/push",
                },
                network_disabled=True,
                remove=True,
            )


if __name__ == "__main__":
    pytest_bazel.main()
