"""Exercise the Environment API, Environment reconciler and PolicyService together on envtest."""

import asyncio
import json
from dataclasses import dataclass
from uuid import uuid4

import grpc
import pytest
from kubernetes_asyncio import client

from agentplane import environment_labels
from agentplane.controlplane.environments.api import environment_service_pb2 as pb, environment_service_pb2_grpc as rpc
from agentplane.net.peertls.config import ENVIRONMENT_CONTROLLER_URI
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.policy.testing.workload_registrations import issue_certificates
from agentplane.proto import volume_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import CertificateAuthority, make_ca

# The serving fixture reads its Pod setup from this ConfigMap.
_POD_SETUP = "test-pod-setup"


@dataclass(frozen=True)
class EnvironmentSite:
    server: KubernetesApiServer
    namespace: str


@dataclass(frozen=True)
class ControllerSite(EnvironmentSite):
    """A namespace of Environments, reconciled by the Environment Controller."""

    policy: PolicyController
    service: rpc.EnvironmentServiceStub
    ca: CertificateAuthority
    storage_pool_uid: str

    async def find(self, name: str) -> pb.EnvironmentDescriptor | None:
        try:
            response = await self.service.GetEnvironmentByName(pb.GetEnvironmentByNameRequest(name=name), timeout=10)
        except grpc.aio.AioRpcError as exc:
            if exc.code() != grpc.StatusCode.NOT_FOUND:
                raise
            return None
        return response.environment

    async def pod_spec(self) -> pb.EnvironmentSpec:
        """A Pod spec with new Volumes."""
        resources = pb.KubernetesResources(cpu="1", memory="1Gi")
        return pb.EnvironmentSpec(
            workspace=pb.WorkspaceSource(
                volume_uid=await self._volume(
                    volume_pb2.VOLUME_PURPOSE_WORKSPACE, volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE
                )
            ),
            harness_store_uid=await self._volume(
                volume_pb2.VOLUME_PURPOSE_HARNESS_STORE, volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE
            ),
            kubernetes_pod=pb.KubernetesPod(
                resources=pb.KubernetesResourceRequirements(requests=resources, limits=resources)
            ),
        )

    async def vm_spec(self) -> pb.EnvironmentSpec:
        """A VM spec with new Volumes."""
        return pb.EnvironmentSpec(
            workspace=pb.WorkspaceSource(
                volume_uid=await self._volume(
                    volume_pb2.VOLUME_PURPOSE_WORKSPACE, volume_pb2.VOLUME_LAYOUT_BLOCK_FILESYSTEM
                )
            ),
            harness_store_uid=await self._volume(
                volume_pb2.VOLUME_PURPOSE_HARNESS_STORE, volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE
            ),
            kubernetes_vm=pb.KubernetesVm(),
        )

    async def _volume(self, purpose: volume_pb2.VolumePurpose, layout: volume_pb2.VolumeLayout) -> str:
        uid = str(uuid4())
        await self.service.CreateVolume(
            pb.CreateVolumeRequest(
                uid=uid, purpose=purpose, layout=layout, pool_uid=self.storage_pool_uid, capacity_bytes=1 << 30
            ),
            timeout=30,
        )
        return uid

    async def create(self, name: str, identity_uid: str) -> pb.CreateEnvironmentResponse:
        return await self.service.CreateEnvironment(
            pb.CreateEnvironmentRequest(name=name, spec=await self.pod_spec(), acting_identity_uid=identity_uid),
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
        async with asyncio.timeout(60), self.policy.client(ENVIRONMENT_CONTROLLER_URI) as registrations:
            while True:
                await issue_certificates(self.server, self.ca, self.namespace)
                pods = await core.list_namespaced_pod(
                    self.namespace, label_selector=f"{environment_labels.ENVIRONMENT_UID_LABEL}={target.uid}"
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
        async with asyncio.timeout(60), self.policy.client(ENVIRONMENT_CONTROLLER_URI) as registrations:
            while True:
                pods = await core.list_namespaced_pod(
                    self.namespace, label_selector=f"{environment_labels.ENVIRONMENT_UID_LABEL}={target.uid}"
                )
                await issue_certificates(self.server, self.ca, self.namespace)
                if not pods.items and await registrations.inspect_workload_registration(self.owner(target)) is None:
                    try:
                        await self.service.GetEnvironment(query, timeout=5)
                    except grpc.aio.AioRpcError as exc:
                        if exc.code() != grpc.StatusCode.NOT_FOUND:
                            raise
                        break
                await asyncio.sleep(0.2)


@pytest.fixture(name="environment")
async def reconciled_site(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> ControllerSite:
    namespace = f"controller-{uuid4().hex[:12]}"
    policy = await policy_controllers.serving(namespace, workload_registrations=True)
    return await controller_site(api_server, policy)


async def controller_site(
    server: KubernetesApiServer, policy: PolicyController, namespace: str | None = None
) -> ControllerSite:
    service = policy.environments
    assert service is not None
    namespace = namespace or policy.namespace
    containers = [
        {"name": "environment-runtime", "image": "tools", "volumeMounts": [{"name": "state", "mountPath": "/state"}]},
        {
            "name": "codex-executor",
            "image": "tools",
            "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}],
        },
    ]
    try:
        await client.CoreV1Api(server.api).create_namespaced_config_map(
            namespace,
            client.V1ConfigMap(
                metadata=client.V1ObjectMeta(name=_POD_SETUP),
                data={
                    "tools": "example.invalid/tools:v1",
                    "pod.json": json.dumps({"spec": {"containers": containers}}),
                },
            ),
        )
    except client.ApiException as error:
        if error.status != 409:
            raise
    pool = await service.CreateStoragePool(
        pb.CreateStoragePoolRequest(
            name="test-volumes",
            idempotency_key="controller-site",
            spec=pb.StoragePoolSpec(kubernetes=pb.KubernetesStoragePool(storage_class="test-volumes")),
        ),
        timeout=10,
    )
    return ControllerSite(server, namespace, policy, service, make_ca("cert-manager test issuer"), pool.pool.uid)
