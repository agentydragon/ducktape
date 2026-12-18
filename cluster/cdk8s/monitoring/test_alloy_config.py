"""Validate the rendered node-local ConfigMaps with Alloy's own component schemas."""

from contextlib import closing
from pathlib import Path

import docker
import pytest_bazel
from cdk8s import App

from cluster.cdk8s.monitoring import alloy, alloy_node_collectors
from devinfra.oci.oci import load_oci_image
from third_party.containers import alloy_config


def test_alloy_configs(tmp_path: Path, scratch_app: App) -> None:
    configs = {
        manifest["metadata"]["name"]: contents
        for manifest in alloy.chart(scratch_app).to_json()
        if manifest["kind"] == "ConfigMap"
        for contents in manifest["data"].values()
    }
    image = load_oci_image(alloy_config.LAYOUT_RLOCATION)
    with closing(docker.from_env()) as client:
        for name in (alloy_node_collectors.TALOS_NAME, alloy_node_collectors.NIXOS_NAME):
            node_config = configs[f"{name}-config"]
            assert 'prometheus.exporter.blackbox "ovh_dns"' in node_config
            config = tmp_path / f"{name}.alloy"
            config.write_text(node_config)
            client.containers.run(
                image,
                # Talos's log receiver is experimental; see alloy.py.
                ["validate", "--stability.level=experimental", "/etc/alloy/config.alloy"],
                volumes={str(config): {"bind": "/etc/alloy/config.alloy", "mode": "ro"}},
                environment={
                    "NODE_NAME": "test-node",
                    "MIMIR_PUSH_URL": "http://mimir.example.invalid/api/v1/push",
                    "LOKI_PUSH_URL": "http://loki.example.invalid/loki/api/v1/push",
                    "TALOS_LISTEN_ADDRESS": "127.0.0.1:13333",
                },
                network_disabled=True,
                remove=True,
            )


if __name__ == "__main__":
    pytest_bazel.main()
