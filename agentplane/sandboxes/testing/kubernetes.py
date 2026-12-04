"""A running Sandbox and its runner Pod on a real Kubernetes API server, recorded as the Sandbox
Controller records them.

This fixture writes Pod and Sandbox status in place of the kubelet and Sandbox Controller.
"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass, replace
from typing import Any, cast
from uuid import uuid4

from kubernetes_asyncio import client as k8s_client

from agentplane import sandbox_resource
from agentplane.crd_group import GROUP, VERSION
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.proto.identity_pb2 import EnvironmentTarget, Identity, SandboxDestination, ServiceAccount
from agentplane.sandboxes.testing.identity import SandboxIdentity
from agentplane.testing.kubernetes import CustomObjectsClient
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import workload_uri

# gazelle:include_dep @pypi//protobuf

SANDBOX = "test-runner"
_MERGE_PATCH = "application/merge-patch+json"
_RUNNER_CREDENTIAL_LABEL = "agentplane.allegedly.works/environment-runtime-credential"
_RUNNER_CREDENTIAL_ID = "0123456789abcdef0123456789abcdef"
_WORKLOAD_CREDENTIALS_PLURAL = "workloadcredentials"


@dataclass(frozen=True)
class SandboxCluster:
    server: KubernetesApiServer
    # The cluster's own namespace, so that tests can share one control plane.
    namespace: str
    # The Sandbox's, its Pod's and its ServiceAccount's.
    name: str
    # The UIDs the API server gave the Sandbox and its Pod.
    uid: str
    pod_uid: str
    # The exact Policy Identity attached to this Sandbox's WorkloadCredential.
    execution_identity_name: str
    execution_identity_uid: str
    credential_id: str = _RUNNER_CREDENTIAL_ID

    @property
    def identity(self) -> SandboxIdentity:
        return SandboxIdentity(namespace=self.namespace, name=self.name, uid=self.uid)

    @property
    def execution_identity(self) -> Identity:
        return Identity(name=self.execution_identity_name, uid=self.execution_identity_uid)

    @property
    def destination(self) -> SandboxDestination:
        return SandboxDestination(
            owner=ServiceAccount(namespace=self.namespace, name=self.name),
            target=EnvironmentTarget(namespace=self.namespace, name=self.name, uid=self.uid),
        )

    @property
    def environment_runtime_identity_uri(self) -> str:
        return workload_uri(self.namespace, self.name, self.credential_id)

    async def pod_token(self, audience: str) -> str:
        """A token bound to the runner Pod, as its runner container holds one."""
        return await self.server.pod_token(self.namespace, self.name, [audience])

    @property
    def custom_objects(self) -> CustomObjectsClient:
        return cast(CustomObjectsClient, k8s_client.CustomObjectsApi(self.server.api))

    async def sandbox(self) -> dict[str, Any]:
        """The Sandbox as stored."""
        return await self.custom_objects.get_namespaced_custom_object(
            GROUP, VERSION, self.namespace, sandbox_resource.SANDBOXES_PLURAL, self.name
        )

    async def patch_sandbox_status(self, patch: dict[str, Any]) -> None:
        """Merge `patch` into the status, which in a cluster only the Sandbox Controller writes."""
        await self.custom_objects.patch_namespaced_custom_object_status(
            GROUP,
            VERSION,
            self.namespace,
            sandbox_resource.SANDBOXES_PLURAL,
            self.name,
            patch,
            _content_type=_MERGE_PATCH,
        )

    async def _set_runner_binding(self, pod_uid: str | None) -> str:
        """Wait for the workload issuer to reconcile this binding and return its credential ID."""
        binding = {"podUID": pod_uid} if pod_uid else None
        pod = {"name": self.name, "uid": pod_uid} if pod_uid else None
        key = (GROUP, VERSION, self.namespace, _WORKLOAD_CREDENTIALS_PLURAL, self.name)
        record = await self.custom_objects.patch_namespaced_custom_object(
            *key, {"spec": {"binding": binding, "pod": pod}}, _content_type=_MERGE_PATCH
        )
        generation = cast(dict[str, Any], record)["metadata"]["generation"]
        async with asyncio.timeout(15):
            while True:
                status = (await self.custom_objects.get_namespaced_custom_object(*key))["status"]
                if status.get("observedGeneration") == generation and status.get("acceptedBinding") == binding:
                    return str(status["credentialID"])
                await asyncio.sleep(0.05)

    async def replace_runner_pod(self) -> SandboxCluster:
        """Start a successor with the fresh credential the issuer assigns after unbinding its predecessor."""
        core = k8s_client.CoreV1Api(self.server.api)
        await core.delete_namespaced_pod(self.name, self.namespace)
        credential_id = await self._set_runner_binding(None)
        assert credential_id != self.credential_id
        pod = await core.create_namespaced_pod(
            self.namespace,
            k8s_client.V1Pod(
                metadata=k8s_client.V1ObjectMeta(
                    name=self.name,
                    labels={_RUNNER_CREDENTIAL_LABEL: credential_id},
                    owner_references=[
                        k8s_client.V1OwnerReference(
                            api_version=sandbox_resource.SANDBOX_API_VERSION,
                            kind=sandbox_resource.SANDBOX_KIND,
                            name=self.name,
                            uid=self.uid,
                            controller=True,
                        )
                    ],
                ),
                spec=k8s_client.V1PodSpec(
                    service_account_name=self.name,
                    containers=[
                        k8s_client.V1Container(name="environment-runtime", image="registry.test/runner:unused")
                    ],
                ),
            ),
        )
        assert pod.metadata.uid is not None
        pod_uid = pod.metadata.uid
        await core.patch_namespaced_pod_status(
            self.name,
            self.namespace,
            {"status": {"phase": "Running", "podIP": "127.0.0.1", "conditions": [{"type": "Ready", "status": "True"}]}},
        )
        accepted_id = await self._set_runner_binding(pod_uid)
        assert accepted_id == credential_id
        await self.patch_sandbox_status({"status": {"incarnation": {"name": self.name, "uid": pod_uid}}})
        return replace(self, pod_uid=pod_uid, credential_id=credential_id)


@asynccontextmanager
async def sandbox_cluster(
    server: KubernetesApiServer, policy_controllers: PolicyControllers, *, name: str = SANDBOX
) -> AsyncIterator[SandboxCluster]:
    """A namespace of its own on `server` with one Ready, running Sandbox `name` and its runner Pod at 127.0.0.1.

    The Sandbox's execution Identity is created through the namespace's Policy Controller, which `policy_controllers`
    starts, so its UID is the one PolicyService assigned.
    """
    namespace = f"sandboxes-{uuid4().hex[:8]}-test"
    core = k8s_client.CoreV1Api(server.api)
    custom = cast(CustomObjectsClient, k8s_client.CustomObjectsApi(server.api))
    await core.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace)))
    identity = await (await policy_controllers.serving(namespace)).create_identity(
        f"{name}-identity", "Sandbox fixture execution Identity"
    )
    identity_name = identity.identity.name
    identity_uid = identity.identity.uid
    created = await custom.create_namespaced_custom_object(
        GROUP,
        VERSION,
        namespace,
        sandbox_resource.SANDBOXES_PLURAL,
        {
            "apiVersion": sandbox_resource.SANDBOX_API_VERSION,
            "kind": sandbox_resource.SANDBOX_KIND,
            "metadata": {"name": name},
            "spec": {"template": "test-template", "running": True, "identity": {"name": identity_name}},
        },
    )
    uid = created["metadata"]["uid"]
    # The Sandbox Controller runs a Sandbox's Pods as the ServiceAccount of its name.
    await core.create_namespaced_service_account(
        namespace,
        k8s_client.V1ServiceAccount(
            metadata=k8s_client.V1ObjectMeta(
                name=name,
                owner_references=[
                    k8s_client.V1OwnerReference(
                        api_version=sandbox_resource.SANDBOX_API_VERSION,
                        kind=sandbox_resource.SANDBOX_KIND,
                        name=name,
                        uid=uid,
                        controller=True,
                    )
                ],
            )
        ),
    )
    pod = await core.create_namespaced_pod(
        namespace,
        k8s_client.V1Pod(
            metadata=k8s_client.V1ObjectMeta(
                name=name,
                labels={_RUNNER_CREDENTIAL_LABEL: _RUNNER_CREDENTIAL_ID},
                owner_references=[
                    k8s_client.V1OwnerReference(
                        api_version=sandbox_resource.SANDBOX_API_VERSION,
                        kind=sandbox_resource.SANDBOX_KIND,
                        name=name,
                        uid=uid,
                        controller=True,
                    )
                ],
            ),
            spec=k8s_client.V1PodSpec(
                service_account_name=name,
                containers=[k8s_client.V1Container(name="environment-runtime", image="registry.test/runner:unused")],
            ),
        ),
    )
    await core.patch_namespaced_pod_status(
        name,
        namespace,
        {"status": {"phase": "Running", "podIP": "127.0.0.1", "conditions": [{"type": "Ready", "status": "True"}]}},
    )
    cluster = SandboxCluster(
        server=server,
        namespace=namespace,
        name=name,
        uid=uid,
        pod_uid=pod.metadata.uid,
        execution_identity_name=identity_name,
        execution_identity_uid=identity_uid,
    )
    # The Sandbox's WorkloadCredential, accepted for its Pod, as the Policy Controller reports it.
    record = await custom.create_namespaced_custom_object(
        GROUP,
        VERSION,
        namespace,
        _WORKLOAD_CREDENTIALS_PLURAL,
        {
            "apiVersion": f"{GROUP}/{VERSION}",
            "kind": "WorkloadCredential",
            "metadata": {
                "name": name,
                "ownerReferences": [
                    {
                        "apiVersion": sandbox_resource.SANDBOX_API_VERSION,
                        "kind": sandbox_resource.SANDBOX_KIND,
                        "name": name,
                        "uid": uid,
                        "controller": True,
                    }
                ],
            },
            "spec": {
                "subject": {"identity": {"name": identity_name, "uid": identity_uid}},
                "binding": {"podUID": pod.metadata.uid},
                "pod": {"name": name, "uid": pod.metadata.uid},
            },
        },
    )
    await custom.patch_namespaced_custom_object_status(
        GROUP,
        VERSION,
        namespace,
        _WORKLOAD_CREDENTIALS_PLURAL,
        name,
        {
            "status": {
                "observedGeneration": record["metadata"]["generation"],
                "credentialID": _RUNNER_CREDENTIAL_ID,
                "uri": cluster.environment_runtime_identity_uri,
                "secretName": f"svid-{name}-{_RUNNER_CREDENTIAL_ID}",
                "acceptedBinding": {"podUID": pod.metadata.uid},
            }
        },
        _content_type=_MERGE_PATCH,
    )
    await cluster.patch_sandbox_status(
        {
            "status": {
                "operatingMode": sandbox_resource.OperatingMode.RUNNING.value,
                "incarnation": {"name": name, "uid": pod.metadata.uid},
                "conditions": [
                    {
                        "type": sandbox_resource.READY,
                        "status": "True",
                        "reason": "PodReady",
                        "message": "",
                        "lastTransitionTime": "2026-09-01T11:00:00Z",
                    }
                ],
            }
        }
    )
    yield cluster
