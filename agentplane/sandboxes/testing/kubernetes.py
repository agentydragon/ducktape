"""A running Sandbox and its runner Pod on a real Kubernetes API server, recorded as the Sandbox
Controller records them.

This fixture writes Pod and Sandbox status in place of the kubelet and Sandbox Controller, and requests the runner's
workload registration through PolicyService as the Sandbox Controller does.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass, replace
from typing import Any, cast
from uuid import uuid4

from kubernetes_asyncio import client as k8s_client

from agentplane import sandbox_resource
from agentplane.crd_group import GROUP, VERSION
from agentplane.policy.v1 import policy_service_pb2
from agentplane.policy_controller.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.policy_controller.testing.workload_registrations import request_registration
from agentplane.proto.identity_pb2 import EnvironmentTarget, Identity, SandboxDestination, ServiceAccount
from agentplane.sandboxes.testing.identity import SandboxIdentity
from agentplane.testing.kubernetes import CustomObjectsClient
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# gazelle:include_dep @pypi//protobuf

SANDBOX = "test-runner"
_MERGE_PATCH = "application/merge-patch+json"
_RUNNER_CREDENTIAL_LABEL = "agentplane.allegedly.works/environment-runtime-credential"


@dataclass(frozen=True)
class SandboxCluster:
    server: KubernetesApiServer
    # Serves the namespace, and issues its workload registrations.
    policy_controller: PolicyController
    # The cluster's own namespace, so that tests can share one control plane.
    namespace: str
    # The Sandbox's, its Pod's and its ServiceAccount's.
    name: str
    # The UIDs the API server gave the Sandbox and its Pod.
    uid: str
    pod_uid: str
    # The exact Policy Identity the runner's workload registration names.
    execution_identity_name: str
    execution_identity_uid: str
    # The runner's registration, as PolicyService issued and accepted it for the Pod.
    credential_id: str
    environment_runtime_identity_uri: str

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

    @property
    def registration_owner(self) -> policy_service_pb2.WorkloadRegistrationOwner:
        """The runner's workload registration, as the Sandbox Controller names it."""
        return policy_service_pb2.WorkloadRegistrationOwner(
            namespace=self.namespace, name=self.name, sandbox_uid=self.uid, subject=self.execution_identity
        )

    async def replace_runner_pod(self) -> SandboxCluster:
        """Start a successor with the fresh credential the issuer assigns after unbinding its predecessor."""
        await k8s_client.CoreV1Api(self.server.api).delete_namespaced_pod(self.name, self.namespace)
        owner = self.registration_owner
        unbound = await request_registration(
            self.policy_controller, self.server, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=owner)
        )
        assert unbound.credential_id != self.credential_id
        pod_uid, uri = await _start_runner_pod(self.server, self.policy_controller, owner, unbound.credential_id)
        await self.patch_sandbox_status({"status": {"incarnation": {"name": self.name, "uid": pod_uid}}})
        return replace(self, pod_uid=pod_uid, credential_id=unbound.credential_id, environment_runtime_identity_uri=uri)


async def _start_runner_pod(
    server: KubernetesApiServer,
    policy: PolicyController,
    owner: policy_service_pb2.WorkloadRegistrationOwner,
    credential_id: str,
) -> tuple[str, str]:
    """Create `owner`'s runner Pod with its registration's fresh `credential_id`, Ready at 127.0.0.1, and bind the
    registration to it; return the Pod's UID and the URI PolicyService accepted for it."""
    core = k8s_client.CoreV1Api(server.api)
    pod = await core.create_namespaced_pod(
        owner.namespace,
        k8s_client.V1Pod(
            metadata=k8s_client.V1ObjectMeta(
                name=owner.name,
                labels={
                    _RUNNER_CREDENTIAL_LABEL: credential_id,
                    sandbox_resource.SANDBOX_LABEL: owner.name,
                    sandbox_resource.SANDBOX_UID_LABEL: owner.sandbox_uid,
                },
            ),
            spec=k8s_client.V1PodSpec(
                service_account_name=owner.name,
                containers=[k8s_client.V1Container(name="environment-runtime", image="registry.test/runner:unused")],
            ),
        ),
    )
    assert pod.metadata.uid is not None
    pod_uid: str = pod.metadata.uid
    await core.patch_namespaced_pod_status(
        owner.name,
        owner.namespace,
        {"status": {"phase": "Running", "podIP": "127.0.0.1", "conditions": [{"type": "Ready", "status": "True"}]}},
    )
    bound = await request_registration(
        policy,
        server,
        policy_service_pb2.EnsureWorkloadRegistrationRequest(
            owner=owner, pod_uid=pod_uid, pod_name=owner.name, expected_credential_id=credential_id
        ),
    )
    assert bound.credential_id == credential_id
    return pod_uid, bound.uri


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
    policy = await policy_controllers.serving(namespace, workload_registrations=True)
    identity = await policy.create_identity(f"{name}-identity", "Sandbox fixture execution Identity")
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
    owner = policy_service_pb2.WorkloadRegistrationOwner(
        namespace=namespace, name=name, sandbox_uid=uid, subject=Identity(name=identity_name, uid=identity_uid)
    )
    unbound = await request_registration(
        policy, server, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=owner)
    )
    pod_uid, uri = await _start_runner_pod(server, policy, owner, unbound.credential_id)
    cluster = SandboxCluster(
        server=server,
        policy_controller=policy,
        namespace=namespace,
        name=name,
        uid=uid,
        pod_uid=pod_uid,
        execution_identity_name=identity_name,
        execution_identity_uid=identity_uid,
        credential_id=unbound.credential_id,
        environment_runtime_identity_uri=uri,
    )
    await cluster.patch_sandbox_status(
        {
            "status": {
                "operatingMode": sandbox_resource.OperatingMode.RUNNING.value,
                "incarnation": {"name": name, "uid": pod_uid},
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
