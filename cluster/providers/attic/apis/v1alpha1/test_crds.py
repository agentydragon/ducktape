"""Exercise the generated provider CRDs against Kubernetes admission."""

from typing import Any

import pytest
import pytest_bazel
import yaml
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException
from python.runfiles import Runfiles

from agentplane.testing.kubernetes_apiserver import kubernetes_apiserver

_GROUP = "attic.m.allegedly.works"


def _cache(name: str, store_dir: str, upstream: list[str]) -> dict[str, Any]:
    return {
        "apiVersion": f"{_GROUP}/v1alpha1",
        "kind": "Cache",
        "metadata": {"name": name},
        "spec": {"forProvider": {"priority": 41, "storeDir": store_dir, "upstreamCacheKeyNames": upstream}},
    }


async def test_cache_admission() -> None:
    directory = Runfiles.CreateOrRaise().root() / "ducktape/cluster/providers/attic/apis/v1alpha1/crds"
    crd_paths = sorted(directory.glob("*.yaml"))
    assert crd_paths

    async with kubernetes_apiserver() as server:
        await server.install_crds(*(yaml.safe_load(path.read_text()) for path in crd_paths))
        await k8s.CoreV1Api(server.api).create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(name="test")))
        api = k8s.CustomObjectsApi(server.api)

        with pytest.raises(ApiException) as duplicate:
            await api.create_namespaced_custom_object(
                _GROUP,
                "v1alpha1",
                "test",
                "caches",
                _cache("dup", "/nix/store", ["cache.nixos.org-1", "cache.nixos.org-1"]),
            )
        assert duplicate.value.status == 422

        await api.create_namespaced_custom_object(
            _GROUP, "v1alpha1", "test", "caches", _cache("valid", "/nix/store", ["cache.nixos.org-1"])
        )
        with pytest.raises(ApiException) as moved:
            await api.patch_namespaced_custom_object(
                _GROUP,
                "v1alpha1",
                "test",
                "caches",
                "valid",
                [{"op": "replace", "path": "/spec/forProvider/storeDir", "value": "/other/store"}],
            )
        assert moved.value.status == 422


if __name__ == "__main__":
    pytest_bazel.main()
