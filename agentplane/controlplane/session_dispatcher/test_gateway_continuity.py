"""Active process and Runtime continuity through independent Environments proxy peers."""

import asyncio
import shlex
from collections.abc import AsyncIterator
from dataclasses import replace
from pathlib import Path
from typing import cast
from uuid import uuid4

import grpc
import pytest
import pytest_bazel

from agentplane.controlplane.environments.api import environment_service_pb2, environment_service_pb2_grpc
from agentplane.controlplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2, session_dispatcher_pb2_grpc
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient, EnvironmentRunner
from agentplane.controlplane.session_dispatcher.runtime_proxy_metadata import (
    ENVIRONMENT_UID_HEADER,
    INCARNATION_UID_HEADER,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import (
    DispatcherProcess,
    run_dispatcher_with_environment,
)
from agentplane.env.api import environment_runtime_pb2_grpc, executor_pb2, executor_pb2_grpc
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.fixtures import history_service, history_writer_namespaces
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion
from agentplane.env.runtime.execution.testing.process_output import ProcessOutput
from agentplane.grpc.calls import ServiceError
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.net.peertls.config import APP_URI, CENTRAL_SAMPLER_URI, RUNTIME_PROXY_URI, SESSIONS_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import session_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.native_gateway_fixtures import runtime_client as environment_control
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.tls import TEST_SERVER_DNS

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/testing:runtime_fixtures
# gazelle:include_dep //agentplane/history_service/testing:fixtures
# gazelle:include_dep //agentplane/testing:native_gateway_fixtures
pytest_plugins = (
    "agentplane.testing.native_gateway_fixtures",
    "agentplane.testing.runtime_fixtures",
    "agentplane.history_service.testing.fixtures",
    "agentplane.env.runtime.execution.testing.executor_companion",
)


__all__ = ["environment_control", "history_service", "history_writer_namespaces"]


@pytest.mark.parametrize("harness", [session_pb2.HARNESS_CODEX], ids=["codex"])
class TestGatewayContinuity:
    @pytest.fixture
    def config(self, config: RunnerTestConfig, executor_companion: ExecutorCompanion) -> RunnerTestConfig:
        return replace(config, executor_url=executor_companion.url, executor_socket=executor_companion.socket)

    @pytest.fixture
    async def gateway_service(
        self,
        api_server: KubernetesApiServer,
        policy_controllers: PolicyControllers,
        environment: EnvironmentCluster,
        tmp_path: Path,
    ) -> AsyncIterator[DispatcherProcess]:
        async with run_dispatcher_with_environment(
            api_server.kubeconfig,
            policy_controller=await policy_controllers.serving(environment.namespace),
            runtime_proxy_executor_callers=(CENTRAL_SAMPLER_URI,),
        ) as gateway:
            yield gateway

    @pytest.fixture
    async def sibling_environment_service(
        self,
        api_server: KubernetesApiServer,
        environment: EnvironmentCluster,
        gateway_service: DispatcherProcess,
        runner: RunningRunner,
    ) -> AsyncIterator[EnvironmentServiceProcess]:
        """A second production Environments peer with an independent Runtime inventory/watch."""
        assert runner.process.exit_code is None
        async with run_environment_service(
            api_server.kubeconfig,
            gateway_service.policy_controller,
            assignment_timeout_s=8,
            caller_uri=APP_URI,
            environment_runtime_ca=gateway_service.environment_service.ca,
            runtime_proxy_readers=(SESSIONS_URI,),
            runtime_proxy_executor_callers=(CENTRAL_SAMPLER_URI,),
        ) as replica:
            replica_client = EnvironmentControlClient(
                control_target=replica.target,
                host_target=replica.runtime_target,
                request_timeout_s=20,
                channel_credentials=replica.channel_credentials(SESSIONS_URI),
            )
            await replica.wait_for_runner(replica_client, environment)
            yield replica

    async def test_runtime_reads_and_incarnation_fences(
        self, sibling_environment_service: EnvironmentServiceProcess, environment: EnvironmentCluster
    ) -> None:
        peer = sibling_environment_service
        metadata = ((ENVIRONMENT_UID_HEADER, environment.uid),)
        async with (
            grpc.aio.secure_channel(peer.runtime_target, peer.channel_credentials(SESSIONS_URI)) as gateway_channel,
            grpc.aio.secure_channel(peer.target, peer.channel_credentials(SESSIONS_URI)) as runtime_channel,
            grpc.aio.secure_channel(peer.target, peer.channel_credentials(APP_URI)) as channel,
        ):
            # A reconnected watch must start with this exact Environment.
            for _ in range(2):
                async with grpc.aio.secure_channel(peer.target, peer.channel_credentials(APP_URI)) as watch_channel:
                    watch = environment_service_pb2_grpc.EnvironmentServiceStub(watch_channel).WatchEnvironment(
                        environment_service_pb2.WatchEnvironmentRequest(environment_uid=environment.uid), timeout=15
                    )
                    observation = await watch.read()
                    assert isinstance(observation, environment_service_pb2.WatchEnvironmentResponse)
                    assert (observation.environment.name, observation.environment.uid) == (
                        environment.name,
                        environment.uid,
                    )
            runtime: environment_runtime_pb2_grpc.EnvironmentRuntimeAsyncStub = (
                environment_runtime_pb2_grpc.EnvironmentRuntimeStub(runtime_channel)
            )
            status = await runtime.GetStatus(
                session_pb2.GetStatusRequest(),
                metadata=(*metadata, (INCARNATION_UID_HEADER, environment.pod_uid)),
                timeout=5,
            )
            assert status.environment_runtime_boot_id
            host = harness_host_pb2_grpc.HarnessHostStub(gateway_channel)
            host_list = host.ListSessions(harness_host_pb2.ListSessionsRequest(), metadata=metadata, timeout=5)
            assert ("x-agentplane-harness-host-session-version", "1") in tuple(await host_list.initial_metadata())
            host_sessions = await host_list
            for session in host_sessions.sessions:
                assert session.WhichOneof("host") == "environment_hosted"
                assert session.environment_hosted.harness.state != harness_host_pb2.HarnessAttachment.STATE_UNSPECIFIED
            assert len({session.session_id for session in host_sessions.sessions}) == len(host_sessions.sessions)
            with pytest.raises(grpc.aio.AioRpcError) as stale_host:
                await host.ListSessions(
                    harness_host_pb2.ListSessionsRequest(),
                    metadata=(*metadata, (INCARNATION_UID_HEADER, "stale-incarnation")),
                    timeout=5,
                )
            assert stale_host.value.code() == grpc.StatusCode.ABORTED
            environments = environment_service_pb2_grpc.EnvironmentServiceStub(channel)
            diagnostics = (
                await environments.GetRuntimeDiagnostics(
                    environment_service_pb2.GetRuntimeDiagnosticsRequest(environment_uid=environment.uid), timeout=5
                )
            ).diagnostics
            assert diagnostics.environment_uid == environment.uid
            assert diagnostics.incarnation_uid == environment.pod_uid
            assert diagnostics.HasField("observed_at")
            assert diagnostics.status.environment_runtime_boot_id == status.environment_runtime_boot_id
            app_runtime = environment_runtime_pb2_grpc.EnvironmentRuntimeStub(channel)
            with pytest.raises(grpc.aio.AioRpcError) as raw_status:
                await app_runtime.GetStatus(session_pb2.GetStatusRequest(), metadata=metadata, timeout=5)
            assert raw_status.value.code() == grpc.StatusCode.PERMISSION_DENIED
            app_host = harness_host_pb2_grpc.HarnessHostStub(channel)
            with pytest.raises(grpc.aio.AioRpcError) as raw_inventory:
                await app_host.ListSessions(harness_host_pb2.ListSessionsRequest(), metadata=metadata, timeout=5)
            assert raw_inventory.value.code() == grpc.StatusCode.UNIMPLEMENTED
            with pytest.raises(grpc.aio.AioRpcError) as stale:
                await runtime.GetStatus(
                    session_pb2.GetStatusRequest(),
                    metadata=(*metadata, (INCARNATION_UID_HEADER, "stale-incarnation")),
                    timeout=5,
                )
            assert stale.value.code() == grpc.StatusCode.ABORTED
            with pytest.raises(grpc.aio.AioRpcError) as lifecycle:
                await runtime.Quiesce(session_pb2.QuiesceRequest(), metadata=metadata, timeout=5)
            assert lifecycle.value.code() == grpc.StatusCode.PERMISSION_DENIED

    async def test_two_environments_peers_keep_one_runtime_binding_and_active_execution(
        self,
        gateway_service: DispatcherProcess,
        sibling_environment_service: EnvironmentServiceProcess,
        environment: EnvironmentCluster,
        runner: RunningRunner,
        tmp_path: Path,
    ) -> None:
        """Independent Environments peers can call one Runtime while either service restarts."""
        assert runner.process.exit_code is None
        gateway_a_client = gateway_service.environment_runtime_client()
        gateway_b_client = EnvironmentControlClient(
            control_target=sibling_environment_service.target,
            host_target=sibling_environment_service.runtime_target,
            request_timeout_s=20,
            channel_credentials=sibling_environment_service.channel_credentials(SESSIONS_URI),
        )
        gateway_a_runner = gateway_a_client.runner(environment.destination)
        gateway_b_runner = gateway_b_client.runner(environment.destination)
        boot_id = (await gateway_a_runner.status()).environment_runtime_boot_id
        assert boot_id

        async def check_runtime(peer: EnvironmentRunner) -> None:
            assert (await peer.status()).environment_runtime_boot_id == boot_id
            await peer.list_sessions(expected_incarnation_uid=environment.pod_uid)

        await gateway_a_runner.list_sessions(expected_incarnation_uid=environment.pod_uid)
        await check_runtime(gateway_b_runner)

        scope = executor_pb2.ExecutionScope(
            destination=environment.destination, expected_incarnation_uid=environment.pod_uid
        )
        scope.session_id = f"gateway-replica-{uuid4().hex}"
        workspace = tmp_path
        ready = workspace / "replica-process-ready"
        release = workspace / "replica-process-release"
        pid_marker = workspace / "replica-process-pids"
        prefix = f"replica-prefix-{uuid4().hex}"
        suffix = f"replica-suffix-{uuid4().hex}"
        process_id = uuid4().hex
        shell = (
            f"printf '%s\\n' \"$$\" >> {shlex.quote(str(pid_marker))}; "
            f"printf '%s' {shlex.quote(prefix)}; "
            f": > {shlex.quote(str(ready))}; "
            f"while [ ! -e {shlex.quote(str(release))} ]; do sleep 0.02; done; "
            f"printf '%s' {shlex.quote(suffix)}"
        )

        async with (
            grpc.aio.secure_channel(
                gateway_service.environment_service.runtime_target,
                gateway_service.environment_service.channel_credentials(CENTRAL_SAMPLER_URI),
            ) as original_channel,
            grpc.aio.secure_channel(
                sibling_environment_service.runtime_target,
                sibling_environment_service.channel_credentials(CENTRAL_SAMPLER_URI),
            ) as sibling_channel,
            grpc.aio.secure_channel(
                gateway_service.target, gateway_service.service_credentials(APP_URI)
            ) as dispatcher_channel,
        ):
            await asyncio.wait_for(original_channel.channel_ready(), timeout=10)
            await asyncio.wait_for(sibling_channel.channel_ready(), timeout=10)
            await asyncio.wait_for(dispatcher_channel.channel_ready(), timeout=10)
            executor_a = executor_pb2_grpc.ExecutorStub(original_channel)
            executor_b = executor_pb2_grpc.ExecutorStub(sibling_channel)
            dispatcher = session_dispatcher_pb2_grpc.SessionDispatcherServiceStub(dispatcher_channel)
            management = environment_service_pb2_grpc.EnvironmentServiceStub(dispatcher_channel)
            request = environment_service_pb2.GetEnvironmentRequest(environment_uid=environment.uid)
            assert (await management.GetEnvironment(request, timeout=5)).environment.uid == environment.uid
            opened = cast(
                grpc.aio.UnaryStreamCall[executor_pb2.OpenSessionRequest, executor_pb2.OpenSessionResponse],
                executor_a.OpenSession(executor_pb2.OpenSessionRequest(scope=scope, request_id=uuid4().hex)),
            )
            opened_response = cast(executor_pb2.OpenSessionResponse, await opened.read())
            assert opened_response.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED
            execution_session_id = opened_response.execution_session_id
            assert execution_session_id
            started = cast(
                executor_pb2.StartProcessResponse,
                await executor_a.StartProcess(
                    executor_pb2.StartProcessRequest(
                        scope=scope,
                        execution_session_id=execution_session_id,
                        request_id=uuid4().hex,
                        process_id=process_id,
                        argv=["/bin/sh", "-c", shell],
                        cwd=workspace.as_uri(),
                    ),
                    timeout=10,
                ),
            )
            assert started.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED
            assert started.process_id == process_id
            async for attempt in assertion_attempts(timeout=15, interval=0.02, reraise=True):
                with attempt:
                    assert ready.exists()
            output = ProcessOutput(scope, execution_session_id, process_id)
            async with asyncio.timeout(15):
                prefix_cursor = await output.expect_prefix(executor_a, prefix.encode())
            process_identity = pid_marker.read_text().splitlines()
            assert len(process_identity) == 1

            # Real Runtime auth rejects stale values before Executor.StartProcess can create a process.
            runtime_client_tls = sibling_environment_service.issue_workload_tls(
                RUNTIME_PROXY_URI, tmp_path / "direct-runtime-proxy-client"
            )
            assert runtime_client_tls.cert_file is not None
            assert runtime_client_tls.key_file is not None
            assert runtime_client_tls.ca_file is not None
            root_certificates, private_key, certificate_chain = await asyncio.gather(
                asyncio.to_thread(Path(runtime_client_tls.ca_file).read_bytes),
                asyncio.to_thread(Path(runtime_client_tls.key_file).read_bytes),
                asyncio.to_thread(Path(runtime_client_tls.cert_file).read_bytes),
            )
            runtime_credentials = grpc.ssl_channel_credentials(
                root_certificates=root_certificates, private_key=private_key, certificate_chain=certificate_chain
            )
            async with grpc.aio.secure_channel(
                runner.control_endpoint.listen_address,
                runtime_credentials,
                options=(("grpc.ssl_target_name_override", TEST_SERVER_DNS),),
            ) as runtime_channel:
                await asyncio.wait_for(runtime_channel.channel_ready(), timeout=10)
                direct_executor = executor_pb2_grpc.ExecutorStub(runtime_channel)
                current_runtime_metadata = {
                    "agentplane-environment-uid": environment.uid,
                    "agentplane-incarnation-uid": environment.pod_uid,
                    "agentplane-environment-runtime-boot-id": boot_id,
                }
                stale_runtime_cases = (
                    (
                        "Environment UID",
                        "agentplane-environment-uid",
                        "stale-environment-uid",
                        grpc.StatusCode.PERMISSION_DENIED,
                    ),
                    ("incarnation UID", "agentplane-incarnation-uid", "stale-incarnation", grpc.StatusCode.UNAVAILABLE),
                    (
                        "Runtime boot ID",
                        "agentplane-environment-runtime-boot-id",
                        "stale-runtime-boot",
                        grpc.StatusCode.UNAVAILABLE,
                    ),
                )
                for label, key, value, code in stale_runtime_cases:
                    stale_metadata = dict(current_runtime_metadata)
                    stale_metadata[key] = value
                    stale_marker = workspace / f"stale-{key}.executed"
                    stale_request = executor_pb2.StartProcessRequest(
                        scope=scope,
                        execution_session_id=execution_session_id,
                        request_id=uuid4().hex,
                        process_id=uuid4().hex,
                        argv=["/bin/sh", "-c", f"touch {shlex.quote(str(stale_marker))}"],
                        cwd=workspace.as_uri(),
                    )
                    with pytest.raises(grpc.aio.AioRpcError) as rejected:
                        await direct_executor.StartProcess(
                            stale_request, metadata=tuple(stale_metadata.items()), timeout=5
                        )
                    assert rejected.value.code() == code, label
                    assert not stale_marker.exists(), f"stale {label} started a process"

            async def resume(
                client: executor_pb2_grpc.ExecutorStub,
            ) -> grpc.aio.UnaryStreamCall[executor_pb2.OpenSessionRequest, executor_pb2.OpenSessionResponse]:
                # Cancelling the prior stream reaches the native Executor asynchronously.
                # Only an explicit rejection before attachment is safe to retry here.
                async with asyncio.timeout(10):
                    while True:
                        stream = cast(
                            grpc.aio.UnaryStreamCall[executor_pb2.OpenSessionRequest, executor_pb2.OpenSessionResponse],
                            client.OpenSession(
                                executor_pb2.OpenSessionRequest(
                                    scope=scope, request_id=uuid4().hex, resume_session_id=execution_session_id
                                )
                            ),
                        )
                        response = cast(executor_pb2.OpenSessionResponse, await stream.read())
                        if (
                            response.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_REJECTED
                            and response.status.message == "session already attached"
                        ):
                            stream.cancel()
                            await asyncio.sleep(0.02)
                            continue
                        assert response.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED, (
                            response.status
                        )
                        assert response.execution_session_id == execution_session_id
                        return stream

            async def check_environment_a_gap() -> None:
                assert gateway_service.environment_service.process.returncode is not None
                await gateway_a_runner.list_sessions(expected_incarnation_uid=environment.pod_uid)
                held = await resume(executor_a)
                held.cancel()
                await check_runtime(gateway_b_runner)
                resumed = await resume(executor_b)
                await output.expect_idle(executor_b)
                resumed.cancel()

            await gateway_service.environment_service.restart(while_stopped=check_environment_a_gap)

            async def check_expired_peer() -> None:
                # A healthy Runtime cannot keep a disconnected replica's inventory fresh.
                async with asyncio.timeout(15):
                    while True:
                        try:
                            await gateway_b_runner.list_sessions(expected_incarnation_uid=environment.pod_uid)
                        except ServiceError as exc:
                            if exc.code != grpc.StatusCode.UNAVAILABLE:
                                raise
                            break
                        await asyncio.sleep(0.2)
                await gateway_a_runner.list_sessions(expected_incarnation_uid=environment.pod_uid)
                replacement = await resume(executor_a)
                replacement.cancel()

            await sibling_environment_service.restart(while_stopped=check_expired_peer)
            await sibling_environment_service.wait_for_runner(gateway_b_client, environment)
            opened.cancel()
            await gateway_service.environment_service.wait_for_runner(gateway_a_client, environment)
            await check_runtime(gateway_a_runner)
            await check_runtime(gateway_b_runner)
            resumed = await resume(executor_a)

            async def check_control_plane_gap() -> None:
                assert gateway_service.process.returncode is not None
                with pytest.raises(grpc.aio.AioRpcError) as dispatcher_unavailable:
                    await dispatcher.ListSessions(session_dispatcher_pb2.ListSessionsRequest(), timeout=0.25)
                assert dispatcher_unavailable.value.code() in {
                    grpc.StatusCode.UNAVAILABLE,
                    grpc.StatusCode.DEADLINE_EXCEEDED,
                }
                await check_runtime(gateway_a_runner)
                await check_runtime(gateway_b_runner)
                await output.expect_idle(executor_a)

            old_control_plane_process = gateway_service.process
            await gateway_service.restart(while_stopped=check_control_plane_gap)
            assert old_control_plane_process.returncode is not None
            await dispatcher.ListSessions(session_dispatcher_pb2.ListSessionsRequest(), timeout=5)
            assert (await management.GetEnvironment(request, timeout=5)).environment.uid == environment.uid
            assert not release.exists()
            release.touch()
            async with asyncio.timeout(15):
                assert await output.read_to_exit(executor_a) == suffix.encode()
            assert output.cursor is not None
            assert output.cursor > prefix_cursor
            assert pid_marker.read_text().splitlines() == process_identity

            fresh_process_id = uuid4().hex
            fresh_marker = workspace / "fresh-post-recovery-command"
            fresh_start = cast(
                executor_pb2.StartProcessResponse,
                await executor_a.StartProcess(
                    executor_pb2.StartProcessRequest(
                        scope=scope,
                        execution_session_id=execution_session_id,
                        request_id=uuid4().hex,
                        process_id=fresh_process_id,
                        argv=[
                            "/bin/sh",
                            "-c",
                            f"printf fresh; printf '%s\\n' \"$$\" >> {shlex.quote(str(fresh_marker))}",
                        ],
                        cwd=workspace.as_uri(),
                    ),
                    timeout=10,
                ),
            )
            assert fresh_start.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED
            assert fresh_start.process_id == fresh_process_id
            fresh = ProcessOutput(scope, execution_session_id, fresh_process_id)
            async with asyncio.timeout(15):
                assert await fresh.read_to_exit(executor_a) == b"fresh"
            assert len(fresh_marker.read_text().splitlines()) == 1
            resumed.cancel()

        await runner.restart()
        await sibling_environment_service.wait_for_runner(gateway_b_client, environment)
        new_boot = (await gateway_a_runner.status()).environment_runtime_boot_id
        assert new_boot
        assert new_boot != boot_id
        assert (await gateway_b_runner.status()).environment_runtime_boot_id == new_boot
        for peer in (gateway_a_runner, gateway_b_runner):
            await peer.list_sessions(expected_incarnation_uid=environment.pod_uid)


if __name__ == "__main__":
    pytest_bazel.main()
