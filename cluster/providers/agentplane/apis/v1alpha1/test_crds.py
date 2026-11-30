"""Exercise the generated Identity CRD against Kubernetes admission."""

from typing import Any

import pytest
import pytest_bazel
import yaml
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException
from python.runfiles import Runfiles

from agentplane.testing.kubernetes_apiserver import kubernetes_apiserver

GROUP = "agentplane.m.allegedly.works"


async def test_generated_crd_requires_a_description_and_does_not_collide_with_the_record_kind() -> None:
    directory = Runfiles.CreateOrRaise().root() / "ducktape/cluster/providers/agentplane/apis/v1alpha1/crds"
    crd_paths = sorted(directory.glob("*.yaml"))
    assert crd_paths

    async with kubernetes_apiserver() as server:
        await server.install_crds(*(yaml.safe_load(path.read_text()) for path in crd_paths))
        await k8s.CoreV1Api(server.api).create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(name="test")))
        api = k8s.CustomObjectsApi(server.api)

        def identity(name: str, description: str) -> dict[str, Any]:
            return {
                "apiVersion": f"{GROUP}/v1alpha1",
                "kind": "Identity",
                "metadata": {"name": name},
                "spec": {"forProvider": {"description": description}},
            }

        await api.create_namespaced_custom_object(
            GROUP, "v1alpha1", "test", "identities", identity("valid", "An agent")
        )
        with pytest.raises(ApiException) as rejected:
            await api.create_namespaced_custom_object(GROUP, "v1alpha1", "test", "identities", identity("empty", ""))
        assert rejected.value.status == 422


if __name__ == "__main__":
    pytest_bazel.main()
