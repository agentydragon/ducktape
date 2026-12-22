"""Exercise the Environment API, Sandbox reconciler and PolicyService together on envtest."""

import asyncio

import grpc
import pytest_bazel
from kubernetes_asyncio import client

from agentplane.controlplane.environments.testing.environment_service_process import run_environment_service
from agentplane.controlplane.environments.v1 import environment_service_pb2 as pb, environment_service_pb2_grpc as rpc
from agentplane.net.peertls.config import SANDBOX_CONTROLLER_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.policy.testing.workload_registrations import issue_certificates
from agentplane.policy.v1 import policy_service_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import make_ca

# gazelle:include_dep //agentplane/policy/testing:fixtures
# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = [
    "testing.postgres_fixtures",
    "agentplane.testing.kubernetes_apiserver_fixtures",
    "agentplane.policy.testing.fixtures",
]


async def test_controller_lifecycle(api_server: KubernetesApiServer, policy_controllers: PolicyControllers) -> None:
    namespace = "controller-lifecycle"
    name = "runner"
    policy = await policy_controllers.serving(namespace, workload_registrations=True)
    identity = await policy.create_identity("runner-identity", "Test runner")
    core = client.CoreV1Api(api_server.api)
    ca = make_ca("cert-manager test issuer")
    async with (
        run_environment_service(
            api_server.kubeconfig, policy, caller_uri=SANDBOX_CONTROLLER_URI, runtime_proxy=False, reconcile=True
        ) as peer,
        grpc.aio.secure_channel(peer.target, peer.channel_credentials(SANDBOX_CONTROLLER_URI)) as channel,
        policy.client(SANDBOX_CONTROLLER_URI) as registrations,
        asyncio.timeout(90),
    ):
        service = rpc.EnvironmentServiceStub(channel)
        template = pb.CreateEnvironmentTemplateRequest(name="pod")
        template.spec.update(
            {
                "pod": {
                    "spec": {"containers": [{"name": "environment-runtime", "image": "example.invalid/runner:v1"}]}
                },
                "stateVolume": {
                    "name": "state",
                    "layout": {"type": "DirectoryTree"},
                    "claim": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}},
                },
            }
        )
        await service.CreateEnvironmentTemplate(template, timeout=10)
        created = await service.CreateEnvironment(
            pb.CreateEnvironmentRequest(name=name, template=template.name, acting_identity_uid=identity.identity.uid),
            timeout=15,
        )
        owner = policy_service_pb2.WorkloadRegistrationOwner(
            namespace=namespace, name=name, environment_uid=created.uid
        )
        while True:
            await issue_certificates(api_server, ca, namespace)
            pods = await core.list_namespaced_pod(namespace)
            if pods.items:
                pod = pods.items[0]
                break
            await asyncio.sleep(0.2)
        assert pod.metadata.name == name
        assert await registrations.inspect_workload_registration(owner) is not None
        await core.patch_namespaced_pod_status(
            name,
            namespace,
            {"status": {"phase": "Running", "podIP": "127.0.0.1", "conditions": [{"type": "Ready", "status": "True"}]}},
        )
        query = pb.GetEnvironmentRequest(environment_uid=created.uid)
        watch = service.WatchEnvironment(pb.WatchEnvironmentRequest(environment_uid=created.uid), timeout=30)
        try:
            async for event in watch:
                if event.environment.observed_state.runtime_incarnation_uid == pod.metadata.uid:
                    break
            else:
                raise AssertionError("Environment watch ended before the controller reported the Pod")
        finally:
            watch.cancel()
        await service.SuspendEnvironment(pb.SuspendEnvironmentRequest(environment_uid=created.uid), timeout=10)
        watch = service.WatchEnvironment(pb.WatchEnvironmentRequest(environment_uid=created.uid), timeout=45)
        try:
            async for event in watch:
                if event.environment.observed_state.operating_mode == pb.OPERATING_MODE_SUSPENDED:
                    break
            else:
                raise AssertionError("Environment watch ended before suspension")
        finally:
            watch.cancel()
        await service.DeleteEnvironment(pb.DeleteEnvironmentRequest(environment_uid=created.uid), timeout=10)
        while True:
            pods = await core.list_namespaced_pod(namespace)
            await issue_certificates(api_server, ca, namespace)
            claims = await core.list_namespaced_persistent_volume_claim(namespace)
            if not pods.items:
                # envtest lacks the PVC protection controller.
                for claim in claims.items:
                    if claim.metadata.deletion_timestamp and "kubernetes.io/pvc-protection" in (
                        claim.metadata.finalizers or []
                    ):
                        claim.metadata.finalizers.remove("kubernetes.io/pvc-protection")
                        try:
                            await core.replace_namespaced_persistent_volume_claim(claim.metadata.name, namespace, claim)
                        except client.ApiException as error:
                            if error.status not in {404, 409}:
                                raise
                if not claims.items and await registrations.inspect_workload_registration(owner) is None:
                    try:
                        await service.GetEnvironment(query, timeout=5)
                    except grpc.aio.AioRpcError as exc:
                        if exc.code() != grpc.StatusCode.NOT_FOUND:
                            raise
                        break
            await asyncio.sleep(0.2)


if __name__ == "__main__":
    pytest_bazel.main()
