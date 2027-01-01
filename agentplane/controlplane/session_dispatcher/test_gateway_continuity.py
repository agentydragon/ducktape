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
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import (
    DispatcherProcess,
    run_dispatcher_with_environment,
)
from agentplane.env.api import executor_pb2, executor_pb2_grpc
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.fixtures import history_service, history_writer_namespaces
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion
from agentplane.env.runtime.execution.testing.process_output import ProcessOutput
from agentplane.grpc.calls import ServiceError
from agentplane.net.peertls.config import APP_URI, SESSIONS_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import session_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.native_gateway_fixtures import runtime_client as environment_control
from agentplane.testing.retry import assertion_attempts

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
            sampler_executor=True,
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
            sampler_executor=True,
        ) as replica:
            replica_client = EnvironmentControlClient(
                control_target=replica.target,
                host_target=replica.runtime_target,
                request_timeout_s=20,
                channel_credentials=replica.channel_credentials(SESSIONS_URI),
            )
            await replica.wait_for_runner(replica_client, environment)
            yield replica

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

        scope = executor_pb2.ExecutionScope(expected_incarnation_uid=environment.pod_uid)
        session_id = str(uuid4())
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
                gateway_service.environment_service.target,
                gateway_service.environment_service.sampler_executor_credentials(
                    environment.execution_identity_uid, session_id
                ),
            ) as original_channel,
            grpc.aio.secure_channel(
                sibling_environment_service.target,
                sibling_environment_service.sampler_executor_credentials(
                    environment.execution_identity_uid, session_id
                ),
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
                executor_a.OpenSession(
                    executor_pb2.OpenSessionRequest(
                        environment_uid=environment.uid, scope=scope, request_id=uuid4().hex
                    )
                ),
            )
            opened_response = cast(executor_pb2.OpenSessionResponse, await opened.read())
            assert opened_response.status.outcome == executor_pb2.ExecutionStatus.OUTCOME_COMPLETED
            execution_session_id = opened_response.execution_session_id
            assert execution_session_id
            started = cast(
                executor_pb2.StartProcessResponse,
                await executor_a.StartProcess(
                    executor_pb2.StartProcessRequest(
                        environment_uid=environment.uid,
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
            output = ProcessOutput(environment.uid, scope, execution_session_id, process_id)
            async with asyncio.timeout(15):
                prefix_cursor = await output.expect_prefix(executor_a, prefix.encode())
            process_identity = pid_marker.read_text().splitlines()
            assert len(process_identity) == 1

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
                                    environment_uid=environment.uid,
                                    scope=scope,
                                    request_id=uuid4().hex,
                                    resume_session_id=execution_session_id,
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
                # The Gateway still serves HarnessHost, but only peer B can attach to the Executor.
                opened.cancel()
                with pytest.raises(grpc.aio.AioRpcError) as peer_unavailable:
                    await executor_a.ReadProcess(
                        executor_pb2.ReadProcessRequest(
                            environment_uid=environment.uid,
                            scope=scope,
                            execution_session_id=execution_session_id,
                            request_id=uuid4().hex,
                            process_id=process_id,
                            max_bytes=1024,
                        ),
                        timeout=0.25,
                    )
                assert peer_unavailable.value.code() in {grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED}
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
                        environment_uid=environment.uid,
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
            fresh = ProcessOutput(environment.uid, scope, execution_session_id, fresh_process_id)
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
