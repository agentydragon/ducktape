"""Exercise the Environment API, Sandbox reconciler and PolicyService together on envtest."""

import asyncio
from dataclasses import dataclass
from uuid import uuid4

import grpc
import pytest
from kubernetes_asyncio import client

from agentplane import sandbox_resource
from agentplane.controlplane.environments.api import environment_service_pb2 as pb, environment_service_pb2_grpc as rpc
from agentplane.net.peertls.config import SANDBOX_CONTROLLER_URI
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.policy.testing.workload_registrations import issue_certificates
from agentplane.proto import volume_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import CertificateAuthority, make_ca


@dataclass(frozen=True)
class EnvironmentSite:
    server: KubernetesApiServer
    namespace: str


@dataclass(frozen=True)
class ControllerSite(EnvironmentSite):
    """A namespace of Environments, reconciled by the Sandbox Controller."""

    policy: PolicyController
    service: rpc.EnvironmentServiceStub
    ca: CertificateAuthority
    template: str

    async def find(self, name: str) -> pb.EnvironmentDescriptor | None:
        try:
            response = await self.service.GetEnvironmentByName(pb.GetEnvironmentByNameRequest(name=name), timeout=10)
        except grpc.aio.AioRpcError as exc:
            if exc.code() != grpc.StatusCode.NOT_FOUND:
                raise
            return None
        return response.environment

    async def create_volume(self, purpose: volume_pb2.VolumePurpose = volume_pb2.VOLUME_PURPOSE_HARNESS_STORE) -> str:
        pool = await self.service.CreateStoragePool(
            pb.CreateStoragePoolRequest(
                name="controller-site",
                idempotency_key="controller-site",
                spec=pb.StoragePoolSpec(kubernetes=pb.KubernetesStoragePool(storage_class="test-storage")),
            ),
            timeout=10,
        )
        created = await self.service.CreateVolume(
            pb.CreateVolumeRequest(
                uid=str(uuid4()),
                pool_uid=pool.pool.uid,
                purpose=purpose,
                layout=volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE,
                capacity_bytes=1 << 30,
            ),
            timeout=10,
        )
        return created.volume.uid

    async def create(
        self, name: str, identity_uid: str, *, template: str | None = None
    ) -> pb.CreateEnvironmentResponse:
        template_name = template or self.template
        descriptor = await self.service.GetEnvironmentTemplate(
            pb.GetEnvironmentTemplateRequest(name=template_name), timeout=10
        )
        workspace = ""
        if "workspaceVolume" in descriptor.template.spec:
            workspace = await self.create_volume(volume_pb2.VOLUME_PURPOSE_WORKSPACE)
        return await self.service.CreateEnvironment(
            pb.CreateEnvironmentRequest(
                name=name,
                template=template_name,
                acting_identity_uid=identity_uid,
                harness_store_uid=await self.create_volume(),
                workspace_volume_uid=workspace,
            ),
            timeout=10,
        )

    async def suspend(self, uid: str) -> None:
        await self.service.SuspendEnvironment(pb.SuspendEnvironmentRequest(environment_uid=uid), timeout=10)
        await self.wait_suspended(uid)

    async def remove(self, target: pb.CreateEnvironmentResponse) -> None:
        await self.suspend(target.uid)
        await self.service.DeleteEnvironment(pb.DeleteEnvironmentRequest(environment_uid=target.uid), timeout=10)
        await self.wait_removed(target)

    def owner(self, target: pb.CreateEnvironmentResponse) -> policy_service_pb2.WorkloadRegistrationOwner:
        return policy_service_pb2.WorkloadRegistrationOwner(
            namespace=self.namespace, name=target.name, environment_uid=target.uid
        )

    async def run_pod(self, target: pb.CreateEnvironmentResponse, *, previous_uid: str = "") -> tuple[str, str]:
        """Supply cert-manager and kubelet observations for the controller's Pod."""
        core = client.CoreV1Api(self.server.api)
        async with asyncio.timeout(60), self.policy.client(SANDBOX_CONTROLLER_URI) as registrations:
            while True:
                await issue_certificates(self.server, self.ca, self.namespace)
                pods = await core.list_namespaced_pod(
                    self.namespace, label_selector=f"{sandbox_resource.SANDBOX_UID_LABEL}={target.uid}"
                )
                if pods.items and pods.items[0].metadata.uid != previous_uid:
                    pod = pods.items[0]
                    break
                await asyncio.sleep(0.2)
            assert pod.metadata.name == target.name
            while True:
                registration = await registrations.inspect_workload_registration(self.owner(target))
                if registration and registration.requested_pod_uid == pod.metadata.uid:
                    break
                await issue_certificates(self.server, self.ca, self.namespace)
                await asyncio.sleep(0.1)
            await core.patch_namespaced_pod_status(
                target.name,
                self.namespace,
                {
                    "status": {
                        "phase": "Running",
                        "podIP": "127.0.0.1",
                        "conditions": [{"type": "Ready", "status": "True"}],
                    }
                },
            )
        watch = self.service.WatchEnvironment(pb.WatchEnvironmentRequest(environment_uid=target.uid), timeout=30)
        try:
            async for event in watch:
                if event.environment.observed_state.runtime_incarnation_uid == pod.metadata.uid:
                    return str(pod.metadata.uid), registration.credential_id
            raise AssertionError("Environment watch ended before the controller reported the Pod")
        finally:
            watch.cancel()

    async def wait_suspended(self, uid: str) -> None:
        watch = self.service.WatchEnvironment(pb.WatchEnvironmentRequest(environment_uid=uid), timeout=45)
        try:
            async for event in watch:
                if event.environment.observed_state.operating_mode == pb.OPERATING_MODE_SUSPENDED:
                    break
            else:
                raise AssertionError("Environment watch ended before suspension")
        finally:
            watch.cancel()

    async def wait_removed(self, target: pb.CreateEnvironmentResponse) -> None:
        core = client.CoreV1Api(self.server.api)
        query = pb.GetEnvironmentRequest(environment_uid=target.uid)
        async with asyncio.timeout(60), self.policy.client(SANDBOX_CONTROLLER_URI) as registrations:
            while True:
                pods = await core.list_namespaced_pod(
                    self.namespace, label_selector=f"{sandbox_resource.SANDBOX_UID_LABEL}={target.uid}"
                )
                await issue_certificates(self.server, self.ca, self.namespace)
                claims = await core.list_namespaced_persistent_volume_claim(
                    self.namespace, label_selector=f"{sandbox_resource.SANDBOX_UID_LABEL}={target.uid}"
                )
                if not pods.items:
                    # envtest lacks the PVC protection controller.
                    for claim in claims.items:
                        if claim.metadata.deletion_timestamp and "kubernetes.io/pvc-protection" in (
                            claim.metadata.finalizers or []
                        ):
                            claim.metadata.finalizers.remove("kubernetes.io/pvc-protection")
                            try:
                                await core.replace_namespaced_persistent_volume_claim(
                                    claim.metadata.name, self.namespace, claim
                                )
                            except client.ApiException as error:
                                if error.status not in {404, 409}:
                                    raise
                    if (
                        not claims.items
                        and await registrations.inspect_workload_registration(self.owner(target)) is None
                    ):
                        try:
                            await self.service.GetEnvironment(query, timeout=5)
                        except grpc.aio.AioRpcError as exc:
                            if exc.code() != grpc.StatusCode.NOT_FOUND:
                                raise
                            break
                await asyncio.sleep(0.2)


@pytest.fixture(name="sandbox")
async def reconciled_site(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> ControllerSite:
    namespace = f"controller-{uuid4().hex[:12]}"
    policy = await policy_controllers.serving(namespace, workload_registrations=True)
    return await controller_site(api_server, policy)


async def controller_site(
    server: KubernetesApiServer, policy: PolicyController, namespace: str | None = None
) -> ControllerSite:
    service = policy.environments
    assert service is not None
    template = pb.CreateEnvironmentTemplateRequest(name="pod")
    template.spec.update(
        {
            "pod": {"spec": {"containers": [{"name": "environment-runtime", "image": "example.invalid/runner:v1"}]}},
            "stateVolume": {
                "name": "state",
                "layout": {"type": "DirectoryTree"},
                "claim": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}},
            },
        }
    )
    try:
        await service.CreateEnvironmentTemplate(template, timeout=10)
    except grpc.aio.AioRpcError as exc:
        if exc.code() != grpc.StatusCode.ALREADY_EXISTS:
            raise
    return ControllerSite(
        server, namespace or policy.namespace, policy, service, make_ca("cert-manager test issuer"), template.name
    )
