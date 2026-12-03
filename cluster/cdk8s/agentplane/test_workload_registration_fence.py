"""Exercise the inactive cutover component against a Kubernetes admission server."""

from collections.abc import Awaitable, Callable
from typing import Any, cast

import pytest
import pytest_bazel
from cdk8s import Chart
from kubernetes_asyncio import client as k8s_client
from more_itertools import one

from agentplane.crd_group import GROUP, VERSION
from agentplane.testing.kubernetes_apiserver import dry_run_admitted, kubernetes_apiserver, wait_until_refused
from cluster.cdk8s.agentplane.workload_registration_fence import add_workload_registration_fence

NAMESPACE = "test-fenced-workloads"
OTHER = "test-unfenced-workloads"


def _record(name: str) -> dict[str, Any]:
    return {
        "apiVersion": f"{GROUP}/{VERSION}",
        "kind": "WorkloadCredential",
        "metadata": {"name": name},
        "spec": {"subject": {"identity": {"name": "test-identity"}}},
    }


async def test_registration_fence(scratch_chart: Chart) -> None:
    add_workload_registration_fence(scratch_chart, namespaces={NAMESPACE})
    docs = scratch_chart.to_json()
    policy = one(d for d in docs if d["kind"] == "ValidatingAdmissionPolicy")
    binding = one(d for d in docs if d["kind"] == "ValidatingAdmissionPolicyBinding")
    async with kubernetes_apiserver() as server:
        core = k8s_client.CoreV1Api(server.api)
        for namespace in (NAMESPACE, OTHER):
            await core.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace)))
        records = k8s_client.CustomObjectsApi(server.api)
        plural = "workloadcredentials"
        existing = cast(
            dict[str, Any],
            await records.create_namespaced_custom_object(GROUP, VERSION, NAMESPACE, plural, _record("existing")),
        )
        await server.install_admission_policy(policy, binding, namespaces=[])
        async with server.impersonating("test-old-registration-writer") as impersonating:
            old = k8s_client.CustomObjectsApi(impersonating)

            def create_in(namespace: str) -> Awaitable[object]:
                return old.create_namespaced_custom_object(
                    GROUP, VERSION, namespace, plural, _record("canary"), dry_run="All"
                )

            async def admitted() -> bool:
                return await dry_run_admitted(create_in(NAMESPACE))

            await wait_until_refused(admitted)
            assert await dry_run_admitted(create_in(OTHER))

            async def rejects(write: Callable[[], Awaitable[object]]) -> None:
                with pytest.raises(k8s_client.ApiException, match="Native workload registrations are frozen"):
                    await write()

            await rejects(
                lambda: old.patch_namespaced_custom_object(
                    GROUP,
                    VERSION,
                    NAMESPACE,
                    plural,
                    "existing",
                    [{"op": "add", "path": "/metadata/labels", "value": {"test": "changed"}}],
                )
            )
            await rejects(
                lambda: old.patch_namespaced_custom_object_status(
                    GROUP,
                    VERSION,
                    NAMESPACE,
                    plural,
                    "existing",
                    [{"op": "add", "path": "/status", "value": {"observedGeneration": 1}}],
                )
            )
            await rejects(lambda: old.delete_namespaced_custom_object(GROUP, VERSION, NAMESPACE, plural, "existing"))
        assert await records.get_namespaced_custom_object(GROUP, VERSION, NAMESPACE, plural, "existing") == existing
        # Provisioning and other resource writes are unaffected.
        assert await dry_run_admitted(
            core.create_namespaced_secret(
                NAMESPACE,
                k8s_client.V1Secret(metadata=k8s_client.V1ObjectMeta(name="not-registered-here")),
                dry_run="All",
            )
        )


if __name__ == "__main__":
    pytest_bazel.main()
