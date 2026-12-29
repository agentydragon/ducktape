"""Change the deployment's Pod setup for one test."""

import json
from collections.abc import AsyncIterator, Callable
from contextlib import AsyncExitStack, asynccontextmanager
from typing import Any

from agentplane.system_tests.driver.cluster import Cluster

# The ConfigMap the Environment controller reads at each start (cluster/cdk8s/agentplane/environment_pod.py).
_SETUP = "environment-pod-setup"
_POD_KEY = "pod.json"
_RUNTIME_CONFIG_VOLUME = "environment-runtime-config"
_RUNTIME_CONFIG_KEY = "environment-runtime.json"


@asynccontextmanager
async def changed_pod_setup(
    cluster: Cluster, name: str, change: Callable[[dict[str, Any], dict[str, Any]], None]
) -> AsyncIterator[None]:
    """Start Pods with `change` applied to the setup's Pod spec and Runtime configuration.

    It affects every Pod that starts meanwhile, so the caller must be the only one starting any.
    `name` is a new ConfigMap for the changed configuration."""
    original = (await cluster.get_object("configmap", _SETUP))["data"][_POD_KEY]
    pod = json.loads(original)
    config_volume = next(v for v in pod["spec"]["volumes"] if v["name"] == _RUNTIME_CONFIG_VOLUME)
    runtime_config = json.loads(
        (await cluster.get_object("configmap", config_volume["configMap"]["name"]))["data"][_RUNTIME_CONFIG_KEY]
    )
    config_volume["configMap"]["name"] = name
    change(pod["spec"], runtime_config)

    async def write(value: str) -> None:
        await cluster.kubectl(
            "patch", "configmap", _SETUP, "--type=merge", "-p", json.dumps({"data": {_POD_KEY: value}})
        )

    async with AsyncExitStack() as cleanup:
        await cluster.kubectl(
            "create",
            "-f",
            "-",
            body={
                "apiVersion": "v1",
                "kind": "ConfigMap",
                "metadata": {"name": name, "namespace": cluster.namespace},
                "data": {_RUNTIME_CONFIG_KEY: json.dumps(runtime_config)},
            },
        )
        cleanup.push_async_callback(cluster.kubectl, "delete", "configmap", name, "--wait=false")
        # Restore even when the outcome of this write is unknown.
        cleanup.push_async_callback(write, original)
        await write(json.dumps(pod))
        yield
