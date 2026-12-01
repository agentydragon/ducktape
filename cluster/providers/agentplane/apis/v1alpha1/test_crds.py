"""Exercise the generated managed resource CRDs against Kubernetes admission."""

from typing import Any

import pytest
import pytest_bazel
import yaml
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException
from python.runfiles import Runfiles

from agentplane.testing.kubernetes_apiserver import kubernetes_apiserver

GROUP = "agentplane.m.allegedly.works"


async def test_generated_crds_validate_the_agentplane_specs() -> None:
    directory = Runfiles.CreateOrRaise().root() / "ducktape/cluster/providers/agentplane/apis/v1alpha1/crds"
    crd_paths = sorted(directory.glob("*.yaml"))
    assert crd_paths

    async with kubernetes_apiserver() as server:
        await server.install_crds(*(yaml.safe_load(path.read_text()) for path in crd_paths))
        await k8s.CoreV1Api(server.api).create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(name="test")))
        api = k8s.CustomObjectsApi(server.api)

        def resource(kind: str, name: str, spec: dict[str, Any]) -> dict[str, Any]:
            return {
                "apiVersion": f"{GROUP}/v1alpha1",
                "kind": kind,
                "metadata": {"name": name},
                "spec": {"forProvider": spec},
            }

        action_rule = {
            "type": "action_auto_approve",
            "policy": {
                "type": "argument_schema",
                "actions": {"testGroup": ["testAction"]},
                "schema": {"properties": {"testArgument": {"type": "string"}}, "required": ["testArgument"]},
            },
        }
        for kind, plural, valid, invalid in (
            ("Identity", "identities", {"description": "A test agent"}, {"description": ""}),
            ("PolicySet", "policysets", {"rules": [action_rule]}, {"rules": [{"type": "egress"}]}),
            (
                "PolicyBinding",
                "policybindings",
                {"subject": {"identity": {"name": "test-agent"}}, "policySets": ["test-policy"]},
                {"subject": {"name": "test-sa", "identity": {"name": "test-agent"}}, "policySets": ["test-policy"]},
            ),
        ):
            admitted = await api.create_namespaced_custom_object(
                GROUP, "v1alpha1", "test", plural, resource(kind, "valid", valid)
            )
            assert admitted["spec"]["forProvider"] == valid
            with pytest.raises(ApiException) as rejected:
                await api.create_namespaced_custom_object(
                    GROUP, "v1alpha1", "test", plural, resource(kind, "invalid", invalid)
                )
            assert rejected.value.status == 422


if __name__ == "__main__":
    pytest_bazel.main()
