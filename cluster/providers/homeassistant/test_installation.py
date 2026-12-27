"""Run the provider against a fresh HA and a real Kubernetes API, then adopt in Observe mode."""

import asyncio
import os
import subprocess
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import pytest_bazel
import yaml
from kubernetes_asyncio import client as k8s

from agentplane.testing.kubernetes_apiserver import kubernetes_apiserver
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

GROUP = "homeassistant.m.allegedly.works"
VERSION = "v1alpha1"
NS = "ha-test"
API = f"{GROUP}/{VERSION}"
URL = "http://127.0.0.1:8123"


@contextmanager
def running(binary: str, *args: str, **env: str) -> Iterator[subprocess.Popen[bytes]]:
    path = undeclared_outputs_dir() / f"{binary}.log"
    with (
        path.open("ab") as log,
        subprocess.Popen(
            [os.environ[binary], *args], env=os.environ | env, stdout=log, stderr=subprocess.STDOUT
        ) as proc,
    ):
        try:
            yield proc
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()


def crds() -> list[dict[str, Any]]:
    return [yaml.safe_load(p.read_text()) for p in Path(os.environ["HA_CRDS"]).glob("*.yaml")]


async def test_installation(tmp_path: Path) -> None:
    (tmp_path / "configuration.yaml").write_text("homeassistant:\n  country: US\n")
    async with kubernetes_apiserver() as server:
        await server.install_crds(*crds())
        core = k8s.CoreV1Api(server.api)
        api = k8s.CustomObjectsApi(server.api)
        await core.create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(name=NS)))
        await core.create_namespaced_secret(
            NS, k8s.V1Secret(metadata=k8s.V1ObjectMeta(name="owner"), string_data={"password": "test-only-password"})
        )
        await api.create_namespaced_custom_object(
            GROUP,
            VERSION,
            NS,
            "providerconfigs",
            {
                "apiVersion": API,
                "kind": "ProviderConfig",
                "metadata": {"name": "ha"},
                "spec": {
                    "serverURL": URL,
                    "clientID": URL + "/",
                    "credentials": {
                        "source": "Secret",
                        "secretRef": {"name": "owner", "namespace": NS, "key": "password"},
                    },
                },
            },
        )
        resource: dict[str, Any] = {
            "apiVersion": API,
            "kind": "Installation",
            "metadata": {"name": "ha"},
            "spec": {
                "providerConfigRef": {"name": "ha", "kind": "ProviderConfig"},
                "managementPolicies": ["Observe", "Create", "Update"],
                "forProvider": {
                    "ownerUsername": "manager",
                    "ownerDisplayName": "Manager",
                    "timeZone": "America/Los_Angeles",
                    "tokens": [
                        {"clientName": "owner-test", "secretName": "owner-token"},
                        {"clientName": "reader-test", "secretName": "reader-token", "readOnlyUser": "reader"},
                    ],
                },
            },
        }

        async def wait_ready():
            async with asyncio.timeout(165):
                while True:
                    assert ha.poll() is None
                    assert provider.poll() is None
                    found = await api.get_namespaced_custom_object(GROUP, VERSION, NS, "installations", "ha")
                    status = found.get("status", {})
                    if any(c["type"] == "Ready" and c["status"] == "True" for c in status.get("conditions", [])):
                        return status["atProvider"]["ownerID"]
                    await asyncio.sleep(1)

        async def versions():
            return [
                (await core.read_namespaced_secret(name, NS)).metadata.resource_version
                for name in ("owner-token", "reader-token")
            ]

        with running("HA_BIN", "--skip-pip", "-c", str(tmp_path)) as ha:
            await api.create_namespaced_custom_object(GROUP, VERSION, NS, "installations", resource)
            with running("PROVIDER_BIN", KUBECONFIG=str(server.kubeconfig)) as provider:
                owner = await wait_ready()
                before = await versions()
                await api.delete_namespaced_custom_object(GROUP, VERSION, NS, "installations", "ha")
                async with asyncio.timeout(20):
                    while True:
                        if not (await api.list_namespaced_custom_object(GROUP, VERSION, NS, "installations"))["items"]:
                            break
                        await asyncio.sleep(0.3)

            resource["spec"]["managementPolicies"] = ["Observe"]
            await api.create_namespaced_custom_object(GROUP, VERSION, NS, "installations", resource)
            with running("PROVIDER_BIN", KUBECONFIG=str(server.kubeconfig)) as provider:
                assert await wait_ready() == owner
                assert await versions() == before


if __name__ == "__main__":
    pytest_bazel.main()
