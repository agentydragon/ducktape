"""A chart-deployed sampler Pod connected to the disposable k3s stack's service boundaries."""

import asyncio
import base64
import json
import shutil
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from types import TracebackType
from uuid import uuid4

import grpc
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException

from agentplane.controlplane.environments.api import environment_service_pb2 as env_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2_grpc
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient, EnvironmentRunner
from agentplane.grpc.calls import ServiceError, dial
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.history_service.client import HistoryServiceClient
from agentplane.proto import volume_pb2
from agentplane.proto.identity_pb2 import EnvironmentTarget, Identity, SandboxDestination
from agentplane.system_tests.driver import environment_cleanup
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_READY_SECONDS
from agentplane.system_tests.driver.environment_ownership import release_owned_environments, remember_environment
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient, is_ready
from agentplane.system_tests.driver.identity import (
    LAUNCH_DEFAULT_POLICY_SETS,
    create_scenario_identity,
    delete_scenario_identity,
    identity_ref,
)
from agentplane.system_tests.driver.native_auth import RUNTIME_PROXY_TEST_READER_SECRET
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.tls import service_svid_credentials
from agentplane.system_tests.driver.tracing import tracer
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

SERVICE = "central-sampler"


@dataclass(frozen=True)
class CentralStack:
    dispatcher: session_dispatcher_pb2_grpc.SessionDispatcherServiceAsyncStub
    sampler_host: harness_host_pb2_grpc.HarnessHostStub
    history: HistoryServiceClient
    sandbox: str
    sandbox_uid: str
    environment: EnvironmentServiceClient
    identity: Identity
    incarnation_uid: str
    runner: EnvironmentRunner

    async def sampler_session_status(self, session_id: str) -> harness_host_pb2.Session:
        call = self.sampler_host.ListSessions(harness_host_pb2.ListSessionsRequest(), timeout=10)
        headers = await call.initial_metadata()
        response = await call
        versions = [value for key, value in headers if key == "x-agentplane-harness-host-session-version"]
        assert versions == ["1"], f"unsupported HarnessHost Session version: {versions}"
        (session,) = [entry for entry in response.sessions if entry.session_id == session_id]
        assert session.HasField("central_sampler_v1"), session
        return session

    async def wait_for_runner(self, incarnation_uid: str) -> None:
        """Prove the Gateway has a callable connection to this workload, without replaying mutations."""
        async with asyncio.timeout(15):
            while True:
                try:
                    await self.runner.status(expected_incarnation_uid=incarnation_uid)
                    return
                except ServiceError as error:
                    if error.code not in (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.ABORTED):
                        raise
                await asyncio.sleep(0.05)


async def _pod(cluster: Cluster, core: k8s.CoreV1Api, component: str) -> k8s.V1Pod:
    pods = await core.list_namespaced_pod(cluster.namespace, label_selector=f"app.kubernetes.io/name={component}")
    return next(pod for pod in pods.items if pod.metadata.deletion_timestamp is None)


async def _address(cluster: Cluster, core: k8s.CoreV1Api, service: str, port: int) -> str:
    endpoint = await core.read_namespaced_service(service, cluster.namespace)
    assert endpoint.spec.cluster_ip not in (None, "None"), service
    return f"{endpoint.spec.cluster_ip}:{port}"


@asynccontextmanager
async def _owned_native_environment(
    cluster: Cluster, environment: EnvironmentServiceClient, name: str, template: str, workspace_uid: str
) -> AsyncIterator[tuple[EnvironmentTarget, Identity]]:
    """Own the acknowledged native Sandbox before readiness work and release its Identity last.

    Yields the Sandbox and the exact Identity incarnation it runs as."""
    async with AsyncExitStack() as cleanup:
        identity = await create_scenario_identity(cluster, name, list(LAUNCH_DEFAULT_POLICY_SETS))
        request = env_pb2.CreateEnvironmentRequest(
            name=name,
            template=template,
            acting_identity_uid=identity["uid"],
            attachments=env_pb2.VolumeAttachments(workspace_volume_uid=workspace_uid),
        )
        try:
            target = await environment.create_environment(request)
        except ServiceError as error:
            # Environments can exhaust its two-second watch wait before seeing the new Identity.
            # This refusal precedes creation. Give the same UID one more watch window.
            if error.code != grpc.StatusCode.INVALID_ARGUMENT or error.details != "unknown identity UID":
                raise
            target = await environment.create_environment(request)
        owned: list[EnvironmentTarget] = []
        remember_environment(owned, target)

        async def release(target: EnvironmentTarget) -> None:
            await environment_cleanup.delete_environment(environment, target)

        async def release_owned(
            _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
        ) -> bool:
            await cleanup_without_masking(exc, lambda: release_owned_environments(owned, release))
            return False

        async def delete_identity(
            _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
        ) -> bool:
            await cleanup_without_masking(exc, lambda: delete_scenario_identity(cluster, identity))
            return False

        # Register only after create returned the exact Sandbox UID. An unknown create outcome
        # leaves the Identity for recovery because that Sandbox may already reference it.
        cleanup.push_async_exit(delete_identity)
        cleanup.push_async_exit(release_owned)
        yield target, identity_ref(identity)


async def _diagnostics(cluster: Cluster) -> None:
    with tracer.start_as_current_span(
        "system_test.central_sampler.diagnostics", record_exception=False, set_status_on_exception=False
    ):
        output = undeclared_outputs_dir()
        state = await cluster.kubectl("get", "services,endpointslices,pods", "-o", "json")
        (output / "central-services.json").write_text(state)
        sandbox_pods = [
            pod
            for pod in json.loads(state)["items"]
            if pod.get("kind") == "Pod"
            and pod.get("metadata", {}).get("labels", {}).get("agentplane.allegedly.works/sandbox")
        ]
        if sandbox_pods:
            async with cluster.api_client() as connection:
                core = k8s.CoreV1Api(connection)
                for pod in sandbox_pods:
                    name = pod["metadata"]["name"]
                    pod_output = output / "sandbox-pods" / name
                    pod_output.mkdir(parents=True, exist_ok=True)
                    (pod_output / "pod.json").write_text(json.dumps(pod, indent=2) + "\n")
                    restarted = {
                        status["name"]
                        for status in pod.get("status", {}).get("containerStatuses", [])
                        if status.get("restartCount", 0) > 0
                    }
                    for container in pod.get("spec", {}).get("containers", []):
                        container_name = container["name"]
                        try:
                            log = await core.read_namespaced_pod_log(name, cluster.namespace, container=container_name)
                        except ApiException as error:
                            log = f"Container logs unavailable: {error}"
                        (pod_output / f"{container_name}.log").write_text(log)
                        # A restarted container's own exit reason lives only in its previous log.
                        if container_name in restarted:
                            try:
                                log = await core.read_namespaced_pod_log(
                                    name, cluster.namespace, container=container_name, previous=True
                                )
                            except ApiException as error:
                                log = f"Previous container logs unavailable: {error}"
                            (pod_output / f"{container_name}.previous.log").write_text(log)
        for component in ("sessions", "history-service"):
            (output / f"central-{component}.log").write_text(
                await cluster.kubectl("logs", f"deployment/{component}", "--all-containers")
            )


async def capture_sampler_diagnostics(cluster: Cluster, core: k8s.CoreV1Api | None = None) -> Path:
    """Retain this sampler Pod's logs before another scenario replaces the Pod."""
    if core is None:
        async with cluster.api_client() as connection:
            return await capture_sampler_diagnostics(cluster, k8s.CoreV1Api(connection))

    with tracer.start_as_current_span(
        "system_test.central_sampler.capture_diagnostics", record_exception=False, set_status_on_exception=False
    ):
        pod = await _pod(cluster, core, SERVICE)
        state = await cluster.kubectl("get", "pod", pod.metadata.name, "-o", "json")
        uid = str(pod.metadata.uid)
        output = undeclared_outputs_dir() / "central-sampler-pods" / uid
        output.mkdir(parents=True, exist_ok=True)
        (output / "pod.json").write_text(state)
        containers = [container.name for container in pod.spec.containers]
        containers.extend(container.name for container in pod.spec.init_containers or [])
        for container in containers:
            try:
                log = await core.read_namespaced_pod_log(pod.metadata.name, cluster.namespace, container=container)
            except ApiException as error:
                log = f"Container logs unavailable: {error}"
            (output / f"{container}.log").write_text(log)
        # Preserve the Pod's EmptyDir before the disposable k3s stack tears it down.
        logs = Path(f"/var/lib/kubelet/pods/{uid}/volumes/kubernetes.io~empty-dir/logs")
        if await asyncio.to_thread(logs.exists):
            await asyncio.to_thread(shutil.copytree, logs, output / "sessions", dirs_exist_ok=True)
        return output


@asynccontextmanager
async def central_stack(cluster: Cluster, *, template: str) -> AsyncIterator[CentralStack]:
    async with AsyncExitStack() as cleanup, AsyncExitStack() as stack:
        with tracer.start_as_current_span(
            "system_test.central_sampler.setup", record_exception=False, set_status_on_exception=False
        ):
            stack.push_async_callback(_diagnostics, cluster)
            connection = await stack.enter_async_context(cluster.api_client())
            core = k8s.CoreV1Api(connection)
            sandbox = "systest-central-" + uuid4().hex[:8]
            environment = await cleanup.enter_async_context(native_environment_client(cluster))
            workspace = env_pb2.CreateVolumeRequest(
                uid=str(uuid4()),
                purpose=volume_pb2.VOLUME_PURPOSE_WORKSPACE,
                layout=volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE,
                pool_uid=await environment.create_storage_pool("local-path"),
                capacity_bytes=10 << 30,
            )
            await environment.unary(environment.stub.CreateVolume, workspace)

            async def delete_workspace() -> None:
                async with asyncio.timeout(60):
                    while True:
                        try:
                            await environment.unary(
                                environment.stub.DeleteVolume, env_pb2.DeleteVolumeRequest(uid=workspace.uid)
                            )
                            return
                        except ServiceError as error:
                            if error.code != grpc.StatusCode.UNAVAILABLE:
                                raise
                            await asyncio.sleep(1)

            cleanup.push_async_callback(delete_workspace)
            sandbox_target, sandbox_identity = await cleanup.enter_async_context(
                _owned_native_environment(cluster, environment, sandbox, template, workspace.uid)
            )
            sandbox, uid = sandbox_target.name, sandbox_target.uid
            with tracer.start_as_current_span(
                "system_test.central_sampler.sandbox.ready",
                attributes={"sandbox.name": sandbox, "sandbox.uid": uid, "sandbox.template": template},
            ):
                ready = await environment.wait_for_environment(
                    sandbox_target, is_ready, timeout_s=ENVIRONMENT_READY_SECONDS
                )
            incarnation = ready.observed_state.runtime_incarnation_uid
            sampler_target = await _address(cluster, core, SERVICE, 8083)
            stack.push_async_callback(capture_sampler_diagnostics, cluster, core)
            # Call through the stable Service so Kubernetes can send every request to any replica.
            gateway_target = await _address(cluster, core, "sessions", 8080)
            # Read HarnessHost status as the Sessions principal that owns the sampler Session.
            sampler_client = await core.read_namespaced_secret("sessions-client-workload-tls", cluster.namespace)
            sampler_trust = await core.read_namespaced_config_map("agentplane-workload-ca-bundle", cluster.namespace)
            sampler_credentials = grpc.ssl_channel_credentials(
                root_certificates=sampler_trust.data["ca-certificates.crt"].encode(),
                private_key=base64.b64decode(sampler_client.data["tls.key"]),
                certificate_chain=base64.b64decode(sampler_client.data["tls.crt"]),
            )
            # Sandbox Ready proves leader observation; independently prove the every-replica
            # Environments proxy has a callable snapshot before starting setup.
            # Dispatcher commands and History observations use App; raw reads use the fixture-only reader.
            caller_credentials = await service_svid_credentials(cluster, "app-workload-tls")
            gateway = EnvironmentControlClient(
                control_target=gateway_target,
                request_timeout_s=2,
                channel_credentials=await service_svid_credentials(cluster, RUNTIME_PROXY_TEST_READER_SECRET),
                server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
            )
            destination = SandboxDestination(target=EnvironmentTarget(uid=uid))
            sampler_channel = await stack.enter_async_context(
                dial(
                    sampler_target,
                    channel_credentials=sampler_credentials,
                    server_name=f"{SERVICE}.{cluster.namespace}.svc.cluster.local",
                )
            )
            dispatcher_channel = await stack.enter_async_context(
                dial(
                    await _address(cluster, core, "sessions", 8080),
                    channel_credentials=caller_credentials,
                    server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
                )
            )
            await asyncio.wait_for(dispatcher_channel.channel_ready(), timeout=30)
            history = await stack.enter_async_context(
                HistoryServiceClient(
                    await _address(cluster, core, "history-service", 8080),
                    request_timeout_s=20,
                    channel_credentials=caller_credentials,
                    server_name=f"history-service.{cluster.namespace}.svc.cluster.local",
                )
            )
            deployed = CentralStack(
                dispatcher=session_dispatcher_pb2_grpc.SessionDispatcherServiceStub(dispatcher_channel),
                sampler_host=harness_host_pb2_grpc.HarnessHostStub(sampler_channel),
                history=history,
                sandbox=sandbox,
                sandbox_uid=uid,
                environment=environment,
                identity=sandbox_identity,
                incarnation_uid=incarnation,
                runner=EnvironmentRunner(gateway, destination),
            )
        await deployed.wait_for_runner(incarnation)
        yield deployed


# gazelle:include_dep @pypi//protobuf


# Generated asynchronous gRPC stubs require grpcio types as a direct dependency.
# gazelle:include_dep @pypi//grpcio
