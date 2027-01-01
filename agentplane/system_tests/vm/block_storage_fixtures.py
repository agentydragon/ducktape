"""Envtest fixtures for the block workspace provisioner."""

from collections.abc import AsyncIterator

import pytest
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.vm.block_storage import CLAIM_CAPACITY, STORAGE_CLASS
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# Keep envtest runfiles scoped to the tests that request this plugin.
pytest_plugins = ("agentplane.testing.kubernetes_apiserver_fixtures",)


@pytest.fixture
async def workspace(api_server: KubernetesApiServer) -> AsyncIterator[tuple[k8s.CoreV1Api, Cluster]]:
    core = k8s.CoreV1Api(api_server.api)
    storage_api = k8s.StorageV1Api(api_server.api)
    namespace = await core.create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(generate_name="workspace-test-")))
    cluster = Cluster(
        kubeconfig=api_server.kubeconfig, namespace=namespace.metadata.name, kubectl_command=("unused-kubectl",)
    )
    try:
        assert not (await core.list_persistent_volume()).items
        assert not (await storage_api.list_storage_class()).items
        yield core, cluster
    finally:
        # Envtest discards the isolated namespace and its claims at session teardown.
        # Clear cluster-scoped resources after the case stops its provisioner and loop devices.
        for volume in (await core.list_persistent_volume()).items:
            assert volume.spec.claim_ref.namespace == cluster.namespace
            await core.delete_persistent_volume(volume.metadata.name)
            if volume.metadata.finalizers:
                await core.patch_persistent_volume(
                    volume.metadata.name, [{"op": "remove", "path": "/metadata/finalizers"}]
                )
        try:
            await storage_api.delete_storage_class(STORAGE_CLASS)
        except ApiException as error:
            if error.status != 404:
                raise


def workspace_claim(name: str, *, storage_class: str = STORAGE_CLASS) -> k8s.V1PersistentVolumeClaim:
    return k8s.V1PersistentVolumeClaim(
        metadata=k8s.V1ObjectMeta(name=name),
        spec=k8s.V1PersistentVolumeClaimSpec(
            storage_class_name=storage_class,
            volume_mode="Block",
            access_modes=["ReadWriteOnce"],
            resources=k8s.V1VolumeResourceRequirements(requests={"storage": CLAIM_CAPACITY}),
        ),
    )
