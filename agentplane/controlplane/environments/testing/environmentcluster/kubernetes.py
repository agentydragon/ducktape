"""A controller-managed Sandbox and its envtest runner Pod."""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass, replace
from uuid import uuid4

from kubernetes_asyncio import client as k8s_client

from agentplane.controlplane.environments.api import environment_service_pb2 as pb
from agentplane.controlplane.environments.testing.controller_site import (
    ControllerSite,
    EnvironmentSite,
    controller_site,
)
from agentplane.controlplane.environments.testing.environmentcluster.identity import EnvironmentIdentity
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.proto.identity_pb2 import EnvironmentTarget, Identity, SandboxDestination, ServiceAccount
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import workload_uri

# gazelle:include_dep @pypi//protobuf

ENVIRONMENT = "test-runner"


@dataclass(frozen=True)
class EnvironmentCluster(EnvironmentSite):
    # Serves the namespace, and issues its workload registrations.
    policy_controller: PolicyController
    site: ControllerSite
    name: str
    # The UIDs Environments gave the Sandbox and the API server its Pod.
    uid: str
    pod_uid: str
    # The exact Policy Identity the runner's workload registration names.
    execution_identity_name: str
    execution_identity_uid: str
    # The runner's registration, as PolicyService issued and accepted it for the Pod.
    credential_id: str
    environment_runtime_identity_uri: str

    @property
    def identity(self) -> EnvironmentIdentity:
        return EnvironmentIdentity(namespace=self.namespace, name=self.name, uid=self.uid)

    @property
    def execution_identity(self) -> Identity:
        return Identity(name=self.execution_identity_name, uid=self.execution_identity_uid)

    @property
    def destination(self) -> SandboxDestination:
        return SandboxDestination(
            owner=ServiceAccount(namespace=self.namespace, name=self.name),
            target=EnvironmentTarget(namespace=self.namespace, name=self.name, uid=self.uid),
        )

    async def remove_sandbox(self) -> None:
        await self.site.remove(pb.CreateEnvironmentResponse(name=self.name, uid=self.uid))

    @property
    def registration_owner(self) -> policy_service_pb2.WorkloadRegistrationOwner:
        """The runner's workload registration, as the Sandbox Controller names it."""
        return policy_service_pb2.WorkloadRegistrationOwner(
            namespace=self.namespace, name=self.name, environment_uid=self.uid, subject=self.execution_identity
        )

    async def replace_runner_pod(self) -> EnvironmentCluster:
        """Run the Pod the controller creates once it seals this one, with the fresh credential the issuer assigns.

        The controller records the seal only from a connected Runtime that reports `QUIESCED`, so keep the
        sealed Runtime running until this returns.
        """
        pod_uid, credential_id = await self.site.run_pod(
            pb.CreateEnvironmentResponse(name=self.name, uid=self.uid), previous_uid=self.pod_uid
        )
        assert credential_id != self.credential_id
        return replace(
            self,
            pod_uid=pod_uid,
            credential_id=credential_id,
            environment_runtime_identity_uri=workload_uri(self.namespace, self.name, credential_id),
        )


@asynccontextmanager
async def environment_cluster(
    server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    *,
    name: str = ENVIRONMENT,
    template: pb.CreateEnvironmentTemplateRequest | None = None,
) -> AsyncIterator[EnvironmentCluster]:
    """A namespace of its own on `server` with one Ready, running Sandbox `name` and its runner Pod at 127.0.0.1.

    The namespace's Policy Controller, which `policy_controllers` starts, checks the Sandbox through the namespace's
    EnvironmentService, and creates its execution Identity, so its UID is the one PolicyService assigned.
    """
    namespace = f"sandboxes-{uuid4().hex[:8]}-test"
    core = k8s_client.CoreV1Api(server.api)
    await core.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace)))
    policy = await policy_controllers.serving(namespace, workload_registrations=True, observe_runtime=True)
    site = await controller_site(server, policy)
    if template is not None:
        await site.service.CreateEnvironmentTemplate(template, timeout=10)
        site = replace(site, template=template.name)
    identity = await policy.create_identity(f"{name}-identity", "Sandbox fixture execution Identity")
    identity_name = identity.identity.name
    identity_uid = identity.identity.uid
    created = await site.create(name, identity_uid)
    uid = created.uid
    pod_uid, credential_id = await site.run_pod(created)
    uri = workload_uri(namespace, name, credential_id)
    cluster = EnvironmentCluster(
        server=server,
        policy_controller=policy,
        site=site,
        namespace=namespace,
        name=name,
        uid=uid,
        pod_uid=pod_uid,
        execution_identity_name=identity_name,
        execution_identity_uid=identity_uid,
        credential_id=credential_id,
        environment_runtime_identity_uri=uri,
    )
    yield cluster
