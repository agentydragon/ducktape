"""Dispatcher queue/Ready system test, independent of the app's HTTP surface."""

import asyncio
import json
import sqlite3
import sys
import tarfile
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager, closing
from pathlib import Path
from typing import Any
from uuid import UUID, uuid4

import grpc
import pytest
import yaml
from google.protobuf.duration_pb2 import Duration
from kubernetes_asyncio import client as k8s
from tenacity import AsyncRetrying, retry_if_exception_type, wait_fixed

from agentplane.controlplane.environments.v1 import (
    environment_service_pb2 as environments_pb,
    environment_service_pb2_grpc,
)
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import (
    session_dispatcher_pb2 as pb,
    session_dispatcher_pb2_grpc,
)
from agentplane.grpc.calls import dial
from agentplane.proto import environment_lifecycle_pb2 as lifecycle_pb, event_log_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.cleanup_diagnostics import capture_without_masking, cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.containerd_task import stopped_container_task
from agentplane.system_tests.driver.dispatcher_operations import session_until
from agentplane.system_tests.driver.dispatcher_transport import forward, service_caller
from agentplane.system_tests.driver.environment_transport import (
    EnvironmentServiceClient,
    is_ready,
    is_stopped,
    record_status,
)
from agentplane.system_tests.driver.fixture_database import psql_command
from agentplane.system_tests.driver.identity import LAUNCH_DEFAULT_POLICY_SETS, identity_ref, scenario_identity
from agentplane.system_tests.driver.native_auth import NATIVE_CLIENT_NAME, NATIVE_CLIENT_SVID_SECRET
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE
from agentplane.system_tests.driver.sandbox_cleanup import delete_sandbox
from agentplane.system_tests.driver.sandbox_diagnostics import (
    archive_runner_data,
    capture_cleanup_diagnostics,
    container_mount_sources,
)
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.system_tests.driver.tls import service_credentials
from agentplane.system_tests.driver.tracing import tracer
from agentplane.testing.retry import assertion_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

WORKLOAD = "sessions"
DATABASE = "session_dispatcher"
BOUND_SECONDS = 300
WAKE_SECONDS = 120
type Dispatcher = session_dispatcher_pb2_grpc.SessionDispatcherAsyncStub


class DispatchFailedError(RuntimeError):
    pass


async def _delete_pod(cluster: Cluster, name: str, uid: str) -> None:
    async with cluster.api_client() as api:
        await k8s.CoreV1Api(api).delete_namespaced_pod(
            name, cluster.namespace, body=k8s.V1DeleteOptions(preconditions=k8s.V1Preconditions(uid=uid))
        )
    await cluster.kubectl("wait", f"pod/{name}", "--for=delete", "--timeout=120s")


async def _cleanup_sandbox(
    crictl_command: tuple[str, ...],
    cluster: Cluster,
    environment: EnvironmentServiceClient,
    target: identity_pb2.EnvironmentTarget,
    *,
    session_ids: list[str],
    command_ids: list[str],
) -> None:
    try:
        await delete_sandbox(environment, target)
    except Exception as error:
        await capture_without_masking(
            error, lambda: capture_cleanup_diagnostics(crictl_command, cluster, target.name, session_ids, command_ids)
        )
        raise


async def _dispatch_until(stub: Dispatcher, session: str, predicate: Callable[[pb.Dispatch], bool]) -> pb.Dispatch:
    with tracer.start_as_current_span("system_test.dispatcher.admission"):
        stream = stub.WatchDispatches(
            pb.WatchDispatchesRequest(filter=pb.DispatchFilter(session_id=session)), timeout=BOUND_SECONDS
        )
        try:
            async for response in stream:
                if not response.HasField("dispatch"):
                    continue
                row = response.dispatch
                _normalize_delivery_state(row)
                if row.state in (pb.DELIVERY_STATE_FAILED, pb.DELIVERY_STATE_UNKNOWN):
                    raise DispatchFailedError(f"{pb.DeliveryState.Name(row.state)}: {row.reason}")
                if predicate(row):
                    return row
        finally:
            stream.cancel()
        raise AssertionError("Dispatch watch ended before the expected state")


def _normalize_delivery_state(dispatch: pb.Dispatch) -> None:
    if dispatch.state not in pb.DeliveryState.values():
        dispatch.state = pb.DELIVERY_STATE_UNKNOWN


@asynccontextmanager
async def _held_delivery_settlement(cluster: Cluster, command: str) -> AsyncIterator[None]:
    # The test gates the real post-admission settlement; no serving-image fault switch is needed.
    command = str(UUID(command))
    setup = f"""
CREATE FUNCTION test_hold_delivery_settlement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.command_id=TG_ARGV[0] AND NEW.state_value={pb.DELIVERY_STATE_RUNNER_ADMITTED} THEN
        PERFORM pg_advisory_xact_lock(16422, 1);
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER test_hold_delivery_settlement BEFORE UPDATE ON dispatch
FOR EACH ROW EXECUTE FUNCTION test_hold_delivery_settlement('{command}');
SELECT pg_advisory_lock(16422, 1);
SELECT 'test-gate-held';
"""
    release = "SELECT pg_advisory_unlock(16422, 1);\nDROP TRIGGER IF EXISTS test_hold_delivery_settlement ON dispatch;\nDROP FUNCTION IF EXISTS test_hold_delivery_settlement();\n"
    async with _held_database_gate(cluster, DATABASE, setup, release):
        yield


@asynccontextmanager
async def _held_database_gate(cluster: Cluster, database: str, setup: str, release: str) -> AsyncIterator[None]:
    process = await asyncio.create_subprocess_exec(
        *cluster.command(*psql_command(database)),
        stdin=asyncio.subprocess.PIPE,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    assert process.stdin is not None
    assert process.stdout is not None
    try:
        process.stdin.write(setup.encode())
        await process.stdin.drain()
        async with asyncio.timeout(30):
            while True:
                line = await process.stdout.readline()
                assert line, "database gate exited before acquiring its lock"
                if line.strip() == b"test-gate-held":
                    break
        yield
    finally:
        if process.returncode is None:
            process.stdin.write(release.encode())
            await process.stdin.drain()
            try:
                _, stderr = await asyncio.wait_for(process.communicate(), timeout=30)
            except BaseException:
                if process.returncode is None:
                    process.kill()
                await process.wait()
                raise
            assert process.returncode == 0, stderr.decode()


async def _wait_for_blocked_settlement(cluster: Cluster, command: str) -> dict[str, object]:
    command = str(UUID(command))
    async for attempt in assertion_attempts(timeout=BOUND_SECONDS, interval=0.1, reraise=True):
        with attempt:
            query = f"""
SELECT json_build_object('state', d.state_value, 'attempted', d.delivery_attempted,
    'session_holder', l.holder,
    'settlement_blocked', EXISTS (SELECT 1 FROM pg_locks
        WHERE locktype='advisory' AND classid=16422 AND objid=1 AND NOT granted))
FROM dispatch d JOIN session_delivery_lease l USING (session_id)
WHERE d.command_id='{command}'
"""
            result = await cluster.kubectl(*psql_command(DATABASE, query))
            assert result.strip(), "Session step has not acquired its lease yet"
            row: dict[str, object] = json.loads(result)
            assert row["state"] == pb.DELIVERY_STATE_DELIVERING_TO_RUNNER
            assert row["attempted"] is True
            assert row["settlement_blocked"] is True
            return row
    raise AssertionError("settlement never blocked")


def _crashed_dispatcher_process(
    pod: dict[str, Any], crictl_command: tuple[str, ...]
) -> AbstractAsyncContextManager[None]:
    (container,) = [status for status in pod["status"]["containerStatuses"] if status["name"] == WORKLOAD]
    return stopped_container_task(
        crictl_command,
        container["containerID"].removeprefix("containerd://"),
        executable="control-plane",
        evidence=undeclared_outputs_dir() / "dispatcher-mid-delivery-crash.json",
        evidence_context={"pod_uid": pod["metadata"]["uid"]},
    )


async def _wait_for_dispatcher_replicas(cluster: Cluster, count: int) -> list[dict[str, Any]]:
    async for attempt in assertion_attempts(timeout=120, interval=0.25, reraise=True):
        with attempt:
            pods = json.loads(
                await cluster.kubectl("get", "pods", "-l", f"app.kubernetes.io/name={WORKLOAD}", "-o", "json")
            )
            live = [item for item in pods["items"] if not item["metadata"].get("deletionTimestamp")]
            assert len(live) == count, f"expected {count} live Sessions replicas, found {len(live)}"
            for pod in live:
                assert any(
                    condition["type"] == "Ready" and condition["status"] == "True"
                    for condition in pod["status"].get("conditions", [])
                ), f"Sessions Pod {pod['metadata']['name']} is not Ready"
            return live
    raise AssertionError("Sessions replicas never became ready")


@asynccontextmanager
async def _replace_original_with_peer(
    cluster: Cluster,
    deployment_uid: str,
    evidence: dict[str, object],
    *,
    crictl_command: tuple[str, ...] | None = None,
    before_replacement: Callable[[], Awaitable[None]] | None = None,
) -> AsyncIterator[str]:
    with tracer.start_as_current_span("system_test.dispatcher.peer_lifetime"):
        (original,) = await _wait_for_dispatcher_replicas(cluster, 1)
        original_uid = original["metadata"]["uid"]
        scaled_generation: int | None = None
        try:
            patched = json.loads(
                await cluster.kubectl(
                    "patch",
                    "deployment",
                    WORKLOAD,
                    "--type=json",
                    "-p",
                    json.dumps(
                        [
                            {"op": "test", "path": "/metadata/uid", "value": deployment_uid},
                            {"op": "test", "path": "/spec/replicas", "value": 1},
                            {"op": "replace", "path": "/spec/replicas", "value": 2},
                        ]
                    ),
                    "-o",
                    "json",
                )
            )
            scaled_generation = patched["metadata"]["generation"]
            live = await _wait_for_dispatcher_replicas(cluster, 2)
            assert any(pod["metadata"]["uid"] == original_uid for pod in live), "original Sessions replica disappeared"
            (peer,) = [pod for pod in live if pod["metadata"]["uid"] != original_uid]
            if before_replacement is not None:
                await before_replacement()
            if crictl_command is None:
                await _delete_pod(cluster, original["metadata"]["name"], original_uid)
            else:
                async with _crashed_dispatcher_process(original, crictl_command), cluster.api_client() as api:
                    await k8s.CoreV1Api(api).delete_namespaced_pod(
                        original["metadata"]["name"],
                        cluster.namespace,
                        body=k8s.V1DeleteOptions(preconditions=k8s.V1Preconditions(uid=original_uid)),
                    )
                await cluster.kubectl("wait", f"pod/{original['metadata']['name']}", "--for=delete", "--timeout=120s")
            evidence["original_dispatcher_pod_uid"] = original_uid
            evidence["peer_dispatcher_pod_uid"] = peer["metadata"]["uid"]
            yield peer["metadata"]["name"]
        finally:
            if scaled_generation is not None:
                current = json.loads(await cluster.kubectl("get", "deployment", WORKLOAD, "-o", "json"))
                if (
                    current["metadata"]["uid"] == deployment_uid
                    and current["metadata"]["generation"] == scaled_generation
                ):
                    await cluster.kubectl(
                        "patch",
                        "deployment",
                        WORKLOAD,
                        "--type=json",
                        "-p",
                        json.dumps(
                            [
                                {"op": "test", "path": "/metadata/uid", "value": deployment_uid},
                                {"op": "test", "path": "/metadata/generation", "value": scaled_generation},
                                {"op": "test", "path": "/spec/replicas", "value": 2},
                                {"op": "replace", "path": "/spec/replicas", "value": 1},
                            ]
                        ),
                    )
                    await cluster.kubectl("rollout", "status", f"deployment/{WORKLOAD}", "--timeout=120s")


async def _assert_running_identity_change_rejected(
    environment: EnvironmentServiceClient,
    target: identity_pb2.EnvironmentTarget,
    change: environments_pb.SetEnvironmentIdentityRequest,
    original_identity: str,
) -> None:
    last_unavailable: grpc.aio.AioRpcError | None = None
    try:
        async with asyncio.timeout(30):
            while True:
                with pytest.raises(grpc.aio.AioRpcError) as attempt:
                    await environment.stub.SetEnvironmentIdentity(change, timeout=15)
                error = attempt.value
                if error.code() != grpc.StatusCode.UNAVAILABLE:
                    assert error.code() == grpc.StatusCode.FAILED_PRECONDITION, error
                    return

                # A PolicyService outage can preempt the running-Sandbox admission check.
                # Require the same running Sandbox and Identity before retrying the negative probe.
                last_unavailable = error
                sandbox = await environment.get_environment(target)
                assert sandbox.configuration.running
                assert sandbox.identity_name == original_identity
                await asyncio.sleep(0.25)
    except TimeoutError:
        raise TimeoutError(
            "SetEnvironmentIdentity did not reach the running-Sandbox admission check"
        ) from last_unavailable


async def deployed_dispatcher_waits_for_ready_then_records_runner_admission(
    crictl_command: tuple[str, ...], cluster: Cluster, *, crash_mid_delivery: bool
) -> None:
    deployment = json.loads(await cluster.kubectl("get", "deployment", WORKLOAD, "-o", "json"))
    assert deployment["status"].get("readyReplicas") == 1, "the Dispatcher is not Ready"
    assert deployment["spec"]["replicas"] == 1
    image = deployment["spec"]["template"]["spec"]["containers"][0]["image"]
    policies = list(LAUNCH_DEFAULT_POLICY_SETS)
    suffix = uuid4().hex[:8]
    sandbox, session, command = (f"systest-dispatch-{suffix}", str(uuid4()), str(uuid4()))
    evidence: dict[str, object] = {
        "namespace": cluster.namespace,
        "image": image,
        "sandbox": sandbox,
        "session": session,
        "command": command,
        "passed": False,
        "policy_sets": policies,
    }
    path = undeclared_outputs_dir() / "dispatcher-deployed.json"
    path.write_text(json.dumps(evidence, indent=2) + "\n")
    async with AsyncExitStack() as stack:
        authentication, caller, _caller_uid = await service_caller(
            cluster, NATIVE_CLIENT_NAME, certificate_secret=NATIVE_CLIENT_SVID_SECRET
        )
        environment = await stack.enter_async_context(native_environment_client(cluster))
        identities = await stack.enter_async_context(AsyncExitStack())
        identity = await identities.enter_async_context(scenario_identity(cluster, sandbox, policies))
        target_handle = await environment.create_environment(
            environments_pb.CreateEnvironmentRequest(
                name=sandbox, template=POD_TEMPLATE, acting_identity_uid=identity["uid"]
            )
        )
        uid = target_handle.uid
        evidence["sandbox_uid"] = uid
        cleaned = False

        async def cleanup(error: BaseException | None = None) -> None:
            if not cleaned:
                if isinstance(error, Exception):
                    await capture_without_masking(
                        error,
                        lambda: capture_cleanup_diagnostics(crictl_command, cluster, sandbox, [session], [command]),
                    )
                await _cleanup_sandbox(
                    crictl_command, cluster, environment, target_handle, session_ids=[session], command_ids=[command]
                )

        async def cleanup_on_exit(
            _exception_type: type[BaseException] | None, error: BaseException | None, _traceback: object
        ) -> bool:
            await cleanup_without_masking(error, lambda: cleanup(error))
            return False

        stack.push_async_exit(cleanup_on_exit)
        # EnvironmentService creates running Environments. Stopping this one once it is Ready makes the
        # operator's stop, not startup, what the Session waits on.
        await environment.wait_for_environment(target_handle, is_ready, timeout_s=BOUND_SECONDS)
        await environment.suspend_environment(target_handle)
        await environment.wait_for_environment(target_handle, is_stopped, timeout_s=BOUND_SECONDS)
        server_credentials = authentication.channel_credentials
        target = await stack.enter_async_context(forward(cluster))
        channel = await stack.enter_async_context(
            dial(
                target,
                channel_credentials=server_credentials,
                server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
            )
        )
        stub: Dispatcher = session_dispatcher_pb2_grpc.SessionDispatcherStub(channel)
        descriptor = await environment_service_pb2_grpc.EnvironmentServiceStub(channel).GetEnvironment(
            environments_pb.GetEnvironmentRequest(environment_uid=uid), timeout=15
        )
        assert descriptor.uid == uid
        async with dial(
            target,
            channel_credentials=await service_credentials(cluster),
            server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
        ) as anonymous_channel:
            with pytest.raises(grpc.aio.AioRpcError) as unauthenticated:
                await session_dispatcher_pb2_grpc.SessionDispatcherStub(anonymous_channel).ListDispatches(
                    pb.ListDispatchesRequest(filter=pb.DispatchFilter(environment_uid=uid)), timeout=15
                )
            assert unauthenticated.value.code() == grpc.StatusCode.UNAUTHENTICATED

        with pytest.raises(grpc.aio.AioRpcError) as unregistered:
            await stub.ChangeReasoningEffort(
                pb.ChangeReasoningEffortRequest(session_id=session, command_id=command, effort="low"), timeout=15
            )
        assert unregistered.value.code() == grpc.StatusCode.NOT_FOUND
        spec = environment_session_spec(
            sandbox,
            uid,
            harness=session_pb2.HARNESS_CODEX,
            model="chatgpt-sub/oai-responses/gpt-6-luna",
            cwd="/state/workspaces/work",
        )
        created = await stub.CreateSession(
            pb.CreateSessionRequest(session_id=session, spec=spec, identity=identity_ref(identity)), timeout=15
        )
        assert created.session.status.materialization == pb.SessionStatus.MATERIALIZATION_WAITING
        queued = await stub.ChangeReasoningEffort(
            pb.ChangeReasoningEffortRequest(session_id=session, command_id=command, effort="low"), timeout=15
        )
        assert queued.dispatch.state == pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER
        waiting = await session_until(stub, session, lambda row: row.status.reason == "sandbox_operator_requested_stop")
        assert waiting.placement.environment_hosted.environment.uid == uid
        assert created.session.placement_generation == waiting.placement_generation == 1
        assert not waiting.status.HasField("harness_ready")
        assert waiting.status.delivery_blocker.kind == lifecycle_pb.DELIVERY_BLOCKER_KIND_OPERATOR_REQUESTED_STOP
        assert waiting.status.wake_assessment.state == lifecycle_pb.WAKE_STATE_DENIED
        assert waiting.status.wake_assessment.reason == lifecycle_pb.WAKE_REASON_OPERATOR_REQUESTED_STOP
        waiting_sandbox = await environment.get_environment(target_handle)
        assert not waiting_sandbox.configuration.running
        assert waiting_sandbox.actions.wake_generation == 0
        evidence["waiting_reason"] = waiting.status.reason
        caller_view = json.loads(await cluster.kubectl("get", "pod", caller, "-o", "json"))
        evidence["caller_phase"] = caller_view.get("status", {}).get("phase")
        path.write_text(json.dumps(evidence, indent=2) + "\n")
        if not crash_mid_delivery:
            # The stopped Sandbox leaves this command durably queued. Replacing the initial
            # singleton then reading through its peer exercises queue recovery without an app HTTP call.
            peer = await stack.enter_async_context(
                _replace_original_with_peer(cluster, deployment["metadata"]["uid"], evidence)
            )
            peer_target = await stack.enter_async_context(forward(cluster, f"pod/{peer}"))
            peer_channel = await stack.enter_async_context(
                dial(
                    peer_target,
                    channel_credentials=server_credentials,
                    server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
                )
            )
            stub = session_dispatcher_pb2_grpc.SessionDispatcherStub(peer_channel)
            retained = await stub.GetDispatch(pb.GetDispatchRequest(command_id=command), timeout=15)
            assert retained.dispatch.created_at == queued.dispatch.created_at
            assert retained.dispatch.state == pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER

        settlement_gate = AsyncExitStack()
        await stack.enter_async_context(settlement_gate)
        if crash_mid_delivery:
            await settlement_gate.enter_async_context(_held_delivery_settlement(cluster, command))
        resumed = await environment.resume_environment(target_handle)
        assert resumed.wake_generation == 1
        if crash_mid_delivery:
            evidence["blocked_settlement"] = await _wait_for_blocked_settlement(cluster, command)
            peer = await stack.enter_async_context(
                _replace_original_with_peer(
                    cluster, deployment["metadata"]["uid"], evidence, crictl_command=crictl_command
                )
            )
            await settlement_gate.aclose()
            # End the dead replica's delivery lease, activity lease and Sandbox claim instead of sitting them
            # out. Each peer worker retries a held one only when it was due to expire, so wake them too: the
            # delivery worker and Sandbox Controller listen for notifications (the claim is released as a
            # clean drain does), and a Session write makes the activity observer rescan. `postgres/lease`
            # tests cover a lease running out on its own.
            await cluster.kubectl(
                *psql_command(
                    DATABASE,
                    f"""
UPDATE session_delivery_lease SET expires_at=clock_timestamp() WHERE session_id='{UUID(session)!s}';
UPDATE sandbox_activity_watch SET expires_at=clock_timestamp() WHERE sandbox_uid='{UUID(uid)!s}';
UPDATE session SET updated_at=updated_at WHERE session_id='{UUID(session)!s}';
SELECT pg_notify('agentplane_dispatcher_dispatch', '{UUID(session)!s}');
WITH released AS (
    UPDATE environment_records.sandbox_record SET controller_until=clock_timestamp()
    WHERE uid='{UUID(uid)!s}' AND controller_owner<>'{peer}' AND controller_until>clock_timestamp()
    RETURNING namespace,name
)
SELECT pg_notify('sandbox_record_changes', namespace || '/' || name) FROM released;
""",
                )
            )
            peer_target = await stack.enter_async_context(forward(cluster, f"pod/{peer}"))
            peer_channel = await stack.enter_async_context(
                dial(
                    peer_target,
                    channel_credentials=server_credentials,
                    server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
                )
            )
            stub = session_dispatcher_pb2_grpc.SessionDispatcherStub(peer_channel)

        try:
            admitted = await _dispatch_until(stub, session, lambda row: row.state == pb.DELIVERY_STATE_RUNNER_ADMITTED)
        except (DispatchFailedError, grpc.aio.AioRpcError) as error:
            failed_session = await stub.GetSession(pb.GetSessionRequest(session_id=session), timeout=15)
            evidence.update(
                {
                    "failure": str(error),
                    "session_materialization": failed_session.session.status.materialization,
                    "session_reason": failed_session.session.status.reason,
                }
            )
            path.write_text(json.dumps(evidence, indent=2) + "\n")
            raise
        assert admitted.command_id == command
        assert admitted.environment_uid == uid
        assert admitted.admission.event.command_admitted.command.command_id == command
        assert admitted.admission.event.command_admitted.command.change_reasoning_effort.effort == "low"
        session_status = await stub.GetSession(pb.GetSessionRequest(session_id=session), timeout=15)
        assert session_status.session.status.materialization == pb.SessionStatus.MATERIALIZATION_ACCEPTED
        assert session_status.session.placement_generation == waiting.placement_generation
        assert session_status.session.placement == waiting.placement
        observed = await session_until(stub, session, lambda row: row.status.activity.WhichOneof("kind") == "observed")
        assert observed.status.activity.observed.session_id == session
        assert observed.status.activity.observed.WhichOneof("host") == "environment_hosted"
        assert observed.status.HasField("harness_ready")
        assert not observed.status.activity.observed.environment_hosted.HasField("continuation")
        evidence["observed_activity"] = str(observed.status.activity)
        if crash_mid_delivery:
            # Runtime dedupe returns the original admission after the pre-crash reply was lost.
            query = f"""
SELECT json_build_object('attempted',delivery_attempted,'created_at',created_at,
    'reason',reason) FROM dispatch WHERE command_id='{UUID(command)!s}'
"""
            receipt = json.loads(await cluster.kubectl(*psql_command(DATABASE, query)))
            assert receipt["attempted"] is True
            next_command = str(uuid4())
            await stub.ChangeReasoningEffort(
                pb.ChangeReasoningEffortRequest(session_id=session, command_id=next_command, effort="low"), timeout=15
            )
            next_admitted = await _dispatch_until(
                stub,
                session,
                lambda row: row.command_id == next_command and row.state == pb.DELIVERY_STATE_RUNNER_ADMITTED,
            )
            assert next_admitted.admission.cursor > admitted.admission.cursor
            # The real Runtime journal retains one reservation and one admission for the replayed ID.
            archive_dir = undeclared_outputs_dir() / "dispatcher-crash-journal"
            archive_dir.mkdir()
            sources = await container_mount_sources(crictl_command, cluster, sandbox, archive_dir)
            archive = await archive_runner_data(
                crictl_command, cluster, sandbox, [session], archive_dir, mount_sources=sources
            )
            with closing(sqlite3.connect(f"file:{archive['backups'][session]['path']}?mode=ro", uri=True)) as journal:
                admissions = [
                    event_log_pb2.EventEntry.FromString(payload)
                    for (payload,) in journal.execute("SELECT payload FROM event_entry")
                ]
            command_admissions = [
                entry
                for entry in admissions
                if entry.event.HasField("command_admitted")
                and entry.event.command_admitted.command.command_id == command
            ]
            assert len(command_admissions) == 1
            assert command_admissions[0] == admitted.admission
            evidence["next_command"] = next_command
            evidence["replayed_admission_cursor"] = admitted.admission.cursor
        if not crash_mid_delivery:
            await environment.suspend_environment(target_handle)
            await environment.wait_for_environment(target_handle, is_stopped, timeout_s=BOUND_SECONDS)
            suspended = await session_until(
                stub,
                session,
                lambda row: (
                    row.status.activity.WhichOneof("kind") == "environment_down"
                    and row.status.activity.environment_down.cause == pb.SessionActivity.EnvironmentDown.CAUSE_SUSPENDED
                ),
            )
            assert not suspended.status.HasField("harness_ready")
            evidence["suspended_activity"] = str(suspended.status.activity)
            deletion_session = str(uuid4())
            deletion_command = str(uuid4())
            cleanup_sessions = [session, deletion_session]
            cleanup_commands = [command, deletion_command]
            await stub.CreateSession(
                pb.CreateSessionRequest(session_id=deletion_session, spec=spec, identity=identity_ref(identity)),
                timeout=15,
            )
            await stub.ChangeReasoningEffort(
                pb.ChangeReasoningEffortRequest(session_id=deletion_session, command_id=deletion_command, effort="low"),
                timeout=15,
            )
            live = await _wait_for_dispatcher_replicas(cluster, 2)
            assert any(pod["metadata"]["uid"] == evidence["peer_dispatcher_pod_uid"] for pod in live)
            streams = []
            server_credentials = authentication.channel_credentials
            for replica in live:
                target = await stack.enter_async_context(forward(cluster, f"pod/{replica['metadata']['name']}"))
                channel = await stack.enter_async_context(
                    dial(
                        target,
                        channel_credentials=server_credentials,
                        server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
                    )
                )
                reader = session_dispatcher_pb2_grpc.SessionDispatcherStub(channel)
                stream = reader.WatchDispatches(
                    pb.WatchDispatchesRequest(filter=pb.DispatchFilter(session_id=deletion_session)),
                    timeout=BOUND_SECONDS,
                )
                stack.callback(stream.cancel)
                first = await stream.read()
                assert isinstance(first, pb.WatchDispatchesResponse), "Replica watch ended before its initial snapshot"
                assert first.dispatch.command_id == deletion_command
                assert first.dispatch.state == pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER
                streams.append(stream)
            await _cleanup_sandbox(
                crictl_command,
                cluster,
                environment,
                target_handle,
                session_ids=cleanup_sessions,
                command_ids=cleanup_commands,
            )
            cleaned = True
            deleted = await session_until(
                stub,
                session,
                lambda row: (
                    row.status.activity.WhichOneof("kind") == "environment_down"
                    and row.status.activity.environment_down.cause == pb.SessionActivity.EnvironmentDown.CAUSE_DELETED
                    and row.status.detached
                ),
            )
            assert not deleted.status.HasField("harness_ready")
            assert deleted.placement_generation == suspended.placement_generation
            assert deleted.identity == suspended.identity
            evidence["deleted_activity"] = str(deleted.status.activity)
            held = pb.SubmitInputRequest(session_id=session, command_id=str(uuid4()), text="Wait for attachment.")
            pending = await stub.SubmitInput(held, timeout=15)
            assert pending.dispatch.state == pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER
            assert pending.dispatch.environment_uid == uid
            retry = await stub.SubmitInput(held, timeout=15)
            assert retry.dispatch == pending.dispatch
            for stream in streams:
                while True:
                    response = await stream.read()
                    if response == grpc.aio.EOF:
                        raise AssertionError("Replica watch missed the Sandbox deletion outcome")
                    assert isinstance(response, pb.WatchDispatchesResponse)
                    if response.HasField("dispatch"):
                        _normalize_delivery_state(response.dispatch)
                    if response.HasField("dispatch") and response.dispatch.state == pb.DELIVERY_STATE_FAILED:
                        assert response.dispatch.reason == "sandbox_deleted"
                        assert response.dispatch.command_id == deletion_command
                        break
            retained = await stub.GetDispatch(pb.GetDispatchRequest(command_id=deletion_command), timeout=15)
            assert retained.dispatch.state == pb.DELIVERY_STATE_FAILED
            assert retained.dispatch.environment_uid == uid
            listed = await stub.ListDispatches(
                pb.ListDispatchesRequest(filter=pb.DispatchFilter(session_id=deletion_session)), timeout=15
            )
            assert [row.command_id for row in listed.dispatches] == [deletion_command]
            assert listed.dispatches[0].state == retained.dispatch.state
            evidence["deletion_observed_replicas"] = [item["metadata"]["uid"] for item in live]
        else:
            next_identity = await identities.enter_async_context(
                scenario_identity(cluster, f"{sandbox}-next", policies)
            )
            change = environments_pb.SetEnvironmentIdentityRequest(
                environment_uid=target_handle.uid, acting_identity_uid=next_identity["uid"]
            )
            await _assert_running_identity_change_rejected(environment, target_handle, change, identity["name"])
            await environment.suspend_environment(target_handle)
            await environment.wait_for_environment(target_handle, is_stopped, timeout_s=BOUND_SECONDS)
            await environment.stub.SetEnvironmentIdentity(change, timeout=15)
            rebound = await environment.get_environment(target_handle)
            assert rebound.identity_name == next_identity["name"]
            assert rebound.identity_uid == next_identity["uid"]
            retained_session = await stub.GetSession(pb.GetSessionRequest(session_id=session), timeout=15)
            assert retained_session.session.identity == session_status.session.identity
            assert retained_session.session.identity.name == identity["name"]
            next_command = str(uuid4())
            await stub.SubmitInput(
                pb.SubmitInputRequest(
                    session_id=session, command_id=next_command, text="Input to a retained Session after rebinding."
                ),
                timeout=15,
            )
            stream = stub.WatchDispatches(
                pb.WatchDispatchesRequest(filter=pb.DispatchFilter(session_id=session)), timeout=BOUND_SECONDS
            )
            try:
                async for response in stream:
                    if response.HasField("dispatch") and response.dispatch.command_id == next_command:
                        _normalize_delivery_state(response.dispatch)
                        if response.dispatch.state == pb.DELIVERY_STATE_FAILED:
                            assert response.dispatch.reason == "execution_identity_changed"
                            assert not response.dispatch.HasField("admission")
                            break
                        assert response.dispatch.state in (
                            pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER,
                            pb.DELIVERY_STATE_DELIVERING_TO_RUNNER,
                        )
                else:
                    raise AssertionError("Dispatch watch ended before the retained Session's input failed")
            finally:
                stream.cancel()
            evidence["retained_session_after_rebind"] = {
                "command": next_command,
                "reason": "execution_identity_changed",
                "old_identity": identity["name"],
                "new_identity": next_identity["name"],
            }
        await stub.CloseSession(pb.CloseSessionRequest(session_id=session), timeout=15)
        evidence.update(
            {
                "runner_admitted": True,
                "admission_cursor": admitted.admission.cursor,
                "opening_admitted": True,
                "passed": True,
            }
        )
        path.write_text(json.dumps(evidence, indent=2) + "\n")
    evidence["cleanup_complete"] = True
    path.write_text(json.dumps(evidence, indent=2) + "\n")


async def deployed_dispatcher_wakes_only_opted_in_sandbox_for_app_and_notification_sends(
    crictl_command: tuple[str, ...], cluster: Cluster
) -> None:
    async with native_environment_client(cluster) as environment:
        await _wakes_only_opted_in_sandbox(crictl_command, cluster, environment)


async def _wakes_only_opted_in_sandbox(
    crictl_command: tuple[str, ...], cluster: Cluster, environment: EnvironmentServiceClient
) -> None:
    deployments: dict[str, object] = {}
    for name in (WORKLOAD, NATIVE_CLIENT_NAME, "github-observer"):
        deployment = json.loads(await cluster.kubectl("get", "deployment", name, "-o", "json"))
        assert deployment["status"].get("readyReplicas") == deployment["spec"]["replicas"], f"{name} is not Ready"
        deployments[name] = {
            "images": {
                container["name"]: container["image"]
                for container in deployment["spec"]["template"]["spec"]["containers"]
            },
            "init_images": {
                container["name"]: container["image"]
                for container in deployment["spec"]["template"]["spec"].get("initContainers", [])
            },
        }
    gateway_config = json.loads(await cluster.kubectl("get", "configmap", f"{WORKLOAD}-settings", "-o", "json"))
    gateway_settings = yaml.safe_load(gateway_config["data"]["settings.yaml"])
    expected_dispatcher_callers = {
        "spiffe://agentplane/app",
        "spiffe://agentplane/github-observer",
        "spiffe://agentplane/actions",
    }
    assert set(gateway_settings["dispatcher_service_callers"]) == expected_dispatcher_callers

    policies = list(LAUNCH_DEFAULT_POLICY_SETS)
    suffix = uuid4().hex[:8]
    sandbox, session, command = (f"systest-wake-{suffix}", str(uuid4()), str(uuid4()))
    evidence: dict[str, object] = {
        "namespace": cluster.namespace,
        "images": deployments,
        "sandbox": sandbox,
        "session": session,
        "command": command,
        "dispatcher_callers": sorted(expected_dispatcher_callers),
        "passed": False,
        "policy_sets": policies,
    }
    path = undeclared_outputs_dir() / "dispatcher-wake.json"
    path.write_text(json.dumps(evidence, indent=2) + "\n")
    # Closed in cleanup, after the Sandbox that acts as it.
    identities = AsyncExitStack()
    identity = await identities.enter_async_context(scenario_identity(cluster, sandbox, policies))
    target_handle = await environment.create_environment(
        environments_pb.CreateEnvironmentRequest(
            name=sandbox,
            template=POD_TEMPLATE,
            acting_identity_uid=identity["uid"],
            wake_on_send=True,
            idle_suspend_after=Duration(seconds=60),
        )
    )
    uid = target_handle.uid
    evidence["sandbox_uid"] = uid
    cleaned = False

    async def cleanup(error: BaseException | None = None) -> None:
        nonlocal cleaned
        if not cleaned:
            if isinstance(error, Exception):
                await capture_without_masking(
                    error, lambda: capture_cleanup_diagnostics(crictl_command, cluster, sandbox, [session], [command])
                )
            await _cleanup_sandbox(
                crictl_command, cluster, environment, target_handle, session_ids=[session], command_ids=[command]
            )
            await identities.aclose()
            cleaned = True

    try:
        initial = await environment.wait_for_environment(target_handle, is_ready, timeout_s=BOUND_SECONDS)
        initial_incarnation = initial.observed_state.runtime_incarnation_uid
        assert initial_incarnation
        stopped = await environment.wait_for_environment(
            target_handle,
            lambda view: view.observed_state.suspended_by == "Idle" and is_stopped(view),
            timeout_s=BOUND_SECONDS,
        )
        assert stopped.configuration.running
        assert record_status(stopped)["suspendedAtWakeGeneration"] == stopped.actions.wake_generation == 0
        assert (await cluster.get_object("service", WORKLOAD))["spec"]["selector"] == {
            "app.kubernetes.io/name": WORKLOAD
        }
        (original,) = await _wait_for_dispatcher_replicas(cluster, 1)
        app_authentication, app_pod, app_pod_uid = await service_caller(
            cluster, NATIVE_CLIENT_NAME, certificate_secret=NATIVE_CLIENT_SVID_SECRET
        )
        credentials = app_authentication.channel_credentials
        assert credentials is not None

        async def snapshot(pod: dict[str, Any], generation: int) -> None:
            async with EnvironmentServiceClient.connect(
                f"{pod['status']['podIP']}:8080",
                channel_credentials=credentials,
                server_name=f"{WORKLOAD}.{cluster.namespace}.svc.cluster.local",
            ) as client:
                watch = client.stub.WatchEnvironment(
                    environments_pb.WatchEnvironmentRequest(environment_uid=uid), timeout=15
                )
                try:
                    first = await watch.read()
                    assert isinstance(first, environments_pb.WatchEnvironmentResponse)
                    assert first.environment.uid == uid
                    assert first.environment.actions.wake_generation == generation
                finally:
                    watch.cancel()

        await snapshot(original, 0)
        await cluster.kubectl("scale", "deployment/sessions", "--replicas=2")
        replicas = await _wait_for_dispatcher_replicas(cluster, 2)
        (peer,) = [p for p in replicas if p["metadata"]["uid"] != original["metadata"]["uid"]]
        evidence["initial_incarnation"] = initial_incarnation
        # This is the Dispatcher submission-authorization case, not a Runtime-proxy reader.
        notification_authentication, notification_pod, notification_pod_uid = await service_caller(
            cluster, "github-observer", certificate_secret="github-observer-workload-tls"
        )
        evidence["caller_pods"] = {
            "app": {"name": app_pod, "uid": app_pod_uid},
            "github-observer": {"name": notification_pod, "uid": notification_pod_uid},
        }
        path.write_text(json.dumps(evidence, indent=2) + "\n")
        server_credentials = app_authentication.channel_credentials
        async with forward(cluster) as target:
            channel = dial(
                target,
                channel_credentials=server_credentials,
                server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
            )
            try:
                stub: Dispatcher = session_dispatcher_pb2_grpc.SessionDispatcherStub(channel)
                notification_channel = dial(
                    target,
                    channel_credentials=notification_authentication.channel_credentials,
                    server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
                )
                notification_stub = session_dispatcher_pb2_grpc.SessionDispatcherStub(notification_channel)
                created = await stub.CreateSession(
                    pb.CreateSessionRequest(
                        session_id=session,
                        identity=identity_ref(identity),
                        spec=environment_session_spec(
                            sandbox,
                            uid,
                            harness=session_pb2.HARNESS_CODEX,
                            model="chatgpt-sub/oai-responses/gpt-6-luna",
                            cwd="/state/workspaces/work",
                            instructions=f"EARLY_DIAGNOSTIC_PAYLOAD_{sandbox}",
                        ),
                    ),
                    timeout=15,
                )
                queued = await notification_stub.SubmitInput(
                    pb.SubmitInputRequest(
                        session_id=session,
                        command_id=command,
                        text=f"LATE_DIAGNOSTIC_PAYLOAD_{sandbox} Reply with exactly OK and do not use tools.",
                    ),
                    timeout=15,
                )
                assert created.session.status.materialization == pb.SessionStatus.MATERIALIZATION_WAITING
                assert queued.dispatch.state == pb.DELIVERY_STATE_QUEUED_IN_DISPATCHER
                waking = await environment.wait_for_environment(
                    target_handle, lambda view: view.actions.wake_generation == 1, timeout_s=WAKE_SECONDS
                )
                assert waking.configuration.running
                await snapshot(peer, 1)
                assert (await environment.get_environment(target_handle)).actions.wake_generation == 1
                # Both replicas saw the queued work. The shared transaction charges only the winning wake.
                debits = f"""
                    SELECT wake_generation FROM public.wake_attempt WHERE sandbox_uid='{uid}'
                    UNION ALL
                    SELECT wake_generation FROM public.service_wake_attempt WHERE sandbox_uid='{uid}'
                """
                assert (await cluster.kubectl(*psql_command(DATABASE, debits))).strip() == "1"
                evidence["wake_generation"] = waking.actions.wake_generation
                path.write_text(json.dumps(evidence, indent=2) + "\n")

                ready = await environment.wait_for_environment(target_handle, is_ready, timeout_s=BOUND_SECONDS)
                ready_incarnation = ready.observed_state.runtime_incarnation_uid
                assert ready_incarnation
                assert ready_incarnation != initial_incarnation
                admitted = await _dispatch_until(
                    notification_stub, session, lambda row: row.state == pb.DELIVERY_STATE_RUNNER_ADMITTED
                )
                assert admitted.command_id == command
                assert admitted.admission.event.command_admitted.command.submit_input.text == (
                    f"LATE_DIAGNOSTIC_PAYLOAD_{sandbox} Reply with exactly OK and do not use tools."
                )
                async for attempt in assertion_attempts(timeout=BOUND_SECONDS, interval=1, reraise=True):
                    with attempt:
                        session_status = await stub.GetSession(pb.GetSessionRequest(session_id=session), timeout=15)
                        materialization = session_status.session.status.materialization
                        if materialization in (
                            pb.SessionStatus.MATERIALIZATION_FAILED,
                            pb.SessionStatus.MATERIALIZATION_UNKNOWN,
                        ):
                            raise DispatchFailedError(
                                f"Session materialization {materialization}: {session_status.session.status.reason}"
                            )
                        assert materialization == pb.SessionStatus.MATERIALIZATION_ACCEPTED, (
                            f"Session did not reach owner acceptance: {materialization}"
                        )

                await stub.CloseSession(pb.CloseSessionRequest(session_id=session), timeout=15)
                capture_id = uuid4().hex
                archive_dir = undeclared_outputs_dir() / f"dispatcher-data-proof-{sandbox}-{capture_id}"
                archive_dir.mkdir(parents=True)
                mount_sources = await container_mount_sources(crictl_command, cluster, sandbox, archive_dir)
                state_session = mount_sources["/state"] / "sessions" / session
                early_payload = f"EARLY_ARCHIVE_PAYLOAD_{sandbox}".encode()
                late_payload = f"LATE_ARCHIVE_PAYLOAD_{sandbox}".encode()
                late_session_payload = f"LATE_DIAGNOSTIC_PAYLOAD_{sandbox}".encode()
                (state_session / "diagnostic-early.bin").write_bytes(early_payload)
                (mount_sources["/home/runner"] / f"diagnostic-late-{sandbox}.bin").write_bytes(late_payload)

                wal_path = mount_sources["/tmp"] / f"dispatcher-wal-{capture_id}.sqlite"
                wal_db = sqlite3.connect(wal_path)
                try:
                    assert wal_db.execute("PRAGMA journal_mode=WAL").fetchone()[0] == "wal"
                    wal_db.execute("PRAGMA wal_autocheckpoint=0")
                    wal_db.execute("CREATE TABLE event_entry (cursor INTEGER PRIMARY KEY, payload BLOB NOT NULL)")
                    wal_db.executemany(
                        "INSERT INTO event_entry(cursor, payload) VALUES (?, ?)",
                        [(1, early_payload), (2, late_payload)],
                    )
                    wal_db.commit()
                    wal_file = Path(f"{wal_path}-wal")
                    assert await asyncio.to_thread(wal_file.is_file)
                    wal_before = await asyncio.to_thread(wal_file.stat)
                    assert wal_before.st_size > 32
                    archive_manifest = await archive_runner_data(
                        crictl_command,
                        cluster,
                        sandbox,
                        [session],
                        archive_dir,
                        mount_sources=mount_sources,
                        extra_backups=(("wal_probe", wal_path),),
                    )
                    assert archive_manifest["archive"] == "complete", archive_manifest
                    session_backup = Path(archive_manifest["backups"][session]["path"])
                    probe_backup = Path(archive_manifest["backups"]["wal_probe"]["path"])
                    probe = sqlite3.connect(f"file:{probe_backup}?mode=ro", uri=True)
                    try:
                        assert probe.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
                        assert probe.execute("SELECT cursor, payload FROM event_entry ORDER BY cursor").fetchall() == [
                            (1, early_payload),
                            (2, late_payload),
                        ]
                    finally:
                        probe.close()
                    # Online backup must leave the WAL untouched and the live writer usable.
                    wal_after_backup = await asyncio.to_thread(wal_file.stat)
                    assert wal_after_backup.st_size == wal_before.st_size
                    assert wal_after_backup.st_mtime_ns == wal_before.st_mtime_ns
                    wal_db.execute("INSERT INTO event_entry(cursor, payload) VALUES (3, ?)", (b"after-backup",))
                    wal_db.commit()
                    session_db = sqlite3.connect(f"file:{session_backup}?mode=ro", uri=True)
                    try:
                        journal_payloads = [
                            value
                            for (value,) in session_db.execute("SELECT payload FROM event_entry")
                            if isinstance(value, bytes)
                        ]
                        assert any(late_session_payload in value for value in journal_payloads)
                    finally:
                        session_db.close()
                    found_markers: set[str] = set()
                    expected = {
                        f"/sessions/{session}/diagnostic-early.bin": early_payload,
                        f"/diagnostic-late-{sandbox}.bin": late_payload,
                    }
                    with tarfile.open(archive_manifest["archive_path"], "r|") as runner_archive:
                        for member in runner_archive:
                            if not member.isfile():
                                continue
                            for suffix, expected_payload in expected.items():
                                if member.name.endswith(suffix):
                                    archived_file = runner_archive.extractfile(member)
                                    assert archived_file is not None
                                    archived_payload = archived_file.read()
                                    assert archived_payload == expected_payload
                                    found_markers.add(suffix)
                    assert found_markers == set(expected)
                finally:
                    wal_db.close()
                evidence.update(
                    {
                        "ready_incarnation": ready_incarnation,
                        "session_materialization": session_status.session.status.materialization,
                        "dispatch_state": pb.DeliveryState.Name(admitted.state),
                        "dispatch_admission_cursor": admitted.admission.cursor,
                        "runner_data_archive": archive_manifest["archive_path"],
                        "runner_data_manifest": str(archive_dir / "archive-manifest.json"),
                        "passed": True,
                    }
                )
                path.write_text(json.dumps(evidence, indent=2) + "\n")
            finally:
                await channel.close()
                await notification_channel.close()
    finally:
        failure = sys.exception()
        try:
            await cleanup_without_masking(failure, lambda: cleanup(failure))
        finally:
            await cluster.kubectl("scale", "deployment/sessions", "--replicas=1")
            await _wait_for_dispatcher_replicas(cluster, 1)
    evidence["cleanup_complete"] = True
    path.write_text(json.dumps(evidence, indent=2) + "\n")


# gazelle:include_dep @pypi//protobuf


async def _sandbox_owner(cluster: Cluster, name: str) -> str:
    query = f"SELECT controller_owner FROM environment_records.sandbox_record WHERE name='{name}' AND controller_until>clock_timestamp()"
    return (await cluster.kubectl(*psql_command(DATABASE, query))).strip()


async def controller_succession(cluster: Cluster) -> None:
    """Replace the owning Sessions replica while a managed Sandbox is running."""
    sandbox = f"succession-{uuid4().hex[:8]}"

    async def holder(previous: str = "") -> str:
        async for attempt in assertion_attempts(timeout=90, interval=1, reraise=True):
            with attempt:
                owner = await _sandbox_owner(cluster, sandbox)
                assert owner.startswith(WORKLOAD + "-")
                assert owner != previous
                return owner
        raise AssertionError("Sandbox ownership handoff timed out")

    async with AsyncExitStack() as cleanup:
        identity = await cleanup.enter_async_context(
            scenario_identity(cluster, sandbox, list(LAUNCH_DEFAULT_POLICY_SETS))
        )
        async with native_environment_client(cluster) as environment:
            target = await environment.create_environment(
                environments_pb.CreateEnvironmentRequest(
                    name=sandbox, template=POD_TEMPLATE, acting_identity_uid=identity["uid"]
                )
            )
            initial = await environment.wait_for_environment(target, is_ready, timeout_s=BOUND_SECONDS)
            incarnation = initial.observed_state.runtime_incarnation_uid
            assert incarnation
            first = await holder()

        async def continuity() -> None:
            async with native_environment_client(cluster) as environment:
                view = await environment.wait_for_environment(target, is_ready, timeout_s=BOUND_SECONDS)
                assert view.observed_state.runtime_incarnation_uid == incarnation

        uid = (await cluster.get_object("deployment", WORKLOAD))["metadata"]["uid"]
        async with _replace_original_with_peer(cluster, uid, {}):
            await holder(first)
            await continuity()
        await holder(first)
        await continuity()
        async with native_environment_client(cluster) as environment:
            await delete_sandbox(environment, target)


async def controller_mid_pass_crash(cluster: Cluster, crictl_command: tuple[str, ...], phase: str) -> None:
    """Stop the owner during a real database write, without a serving-image fault switch."""
    name = f"crash-{uuid4().hex[:8]}"
    # Each trigger is scoped to one row. Other Environments should still reconcile.
    table, event, condition = {
        "create": ("sandbox_child_create", "DELETE", "OLD.kind='Pod'"),
        "bind": ("environment_runner_credential", "INSERT", "NEW.pod_uid IS NOT NULL"),
        "quiesce": ("environment_lifecycle", "INSERT", "NEW.quiesced_incarnation_uid IS NOT NULL"),
        "remove": ("sandbox_record", "DELETE", "true"),
    }[phase]
    owner_name = (
        "(SELECT name FROM environment_records.sandbox_record WHERE uid=NEW.environment_uid)"
        if event == "INSERT"
        else "OLD.name"
    )
    setup = f"""
CREATE FUNCTION test_hold_controller() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF {owner_name}=TG_ARGV[0] AND ({condition}) THEN
        PERFORM pg_advisory_xact_lock(16422, 2);
    END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER test_hold_controller BEFORE {event} ON environment_records.{table}
FOR EACH ROW EXECUTE FUNCTION test_hold_controller('{name}');
-- Force the two initial claims onto different processes without choosing
-- a winner or writing ownership ourselves. All renewals run normally.
CREATE FUNCTION test_split_owners() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.name=TG_ARGV[0] || '-other' AND OLD.controller_owner IS NULL
       AND NEW.controller_owner=(SELECT controller_owner FROM environment_records.sandbox_record WHERE name=TG_ARGV[0]) THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER test_split_owners BEFORE UPDATE OF controller_owner ON environment_records.sandbox_record
FOR EACH ROW EXECUTE FUNCTION test_split_owners('{name}');
SELECT pg_advisory_lock(16422, 2);
SELECT 'test-gate-held';
"""
    release = f"""
SELECT pg_advisory_unlock(16422, 2);
DROP TRIGGER IF EXISTS test_split_owners ON environment_records.sandbox_record;
DROP FUNCTION IF EXISTS test_split_owners();
DROP TRIGGER IF EXISTS test_hold_controller ON environment_records.{table};
DROP FUNCTION IF EXISTS test_hold_controller();
"""
    async with scenario_identity(cluster, name, list(LAUNCH_DEFAULT_POLICY_SETS)) as identity:

        def request(sandbox: str) -> environments_pb.CreateEnvironmentRequest:
            return environments_pb.CreateEnvironmentRequest(
                name=sandbox, template=POD_TEMPLATE, acting_identity_uid=identity["uid"]
            )

        async with _held_database_gate(cluster, DATABASE, setup, release):
            async with native_environment_client(cluster) as environment:
                target = await environment.create_environment(request(name))
                if phase in ("quiesce", "remove"):
                    await environment.wait_for_environment(target, is_ready, timeout_s=BOUND_SECONDS)
                    await environment.suspend_environment(target)
                if phase == "remove":
                    await environment.wait_for_environment(target, is_stopped, timeout_s=BOUND_SECONDS)
                    await environment.delete_environment(target)
            async with asyncio.timeout(BOUND_SECONDS):
                query = "SELECT EXISTS (SELECT FROM pg_locks WHERE locktype='advisory' AND classid=16422 AND objid=2 AND NOT granted)"
                async for attempt in AsyncRetrying(wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError)):
                    with attempt:
                        assert (await cluster.kubectl(*psql_command(DATABASE, query))).strip() == "t"
            previous = await _sandbox_owner(cluster, name)
            assert previous.startswith(WORKLOAD + "-")
            starting = phase in ("create", "bind")
            pod_uid = (await cluster.get_object("pod", name))["metadata"]["uid"] if starting else None
            uid = (await cluster.get_object("deployment", WORKLOAD))["metadata"]["uid"]
            other_name = f"{name}-other"
            async with native_environment_client(cluster) as environment:
                other = await environment.create_environment(request(other_name))
            peer_owner = ""
            other_incarnation = ""

            async def both_active() -> None:
                nonlocal peer_owner, other_incarnation
                async with native_environment_client(cluster) as client:
                    view = await client.wait_for_environment(other, is_ready, timeout_s=BOUND_SECONDS)
                    other_incarnation = view.observed_state.runtime_incarnation_uid
                    assert other_incarnation
                peer_owner = await _sandbox_owner(cluster, other_name)
                assert peer_owner.startswith(WORKLOAD + "-")
                assert peer_owner != previous
                assert await _sandbox_owner(cluster, name) == previous

            async with (
                _replace_original_with_peer(
                    cluster, uid, {}, crictl_command=crictl_command, before_replacement=both_active
                ),
                native_environment_client(cluster) as environment,
            ):
                view = await environment.wait_for_environment(other, is_ready, timeout_s=BOUND_SECONDS)
                assert view.observed_state.runtime_incarnation_uid == other_incarnation
                assert await _sandbox_owner(cluster, other_name) == peer_owner
                await environment.suspend_environment(other)
                await environment.wait_for_environment(other, is_stopped, timeout_s=BOUND_SECONDS)
                assert await _sandbox_owner(cluster, other_name) == peer_owner
        async with native_environment_client(cluster) as environment:
            if starting:
                ready = await environment.wait_for_environment(target, is_ready, timeout_s=BOUND_SECONDS)
                assert ready.observed_state.runtime_incarnation_uid == pod_uid
                successor = await _sandbox_owner(cluster, name)
                assert successor.startswith(WORKLOAD + "-")
                assert successor != previous
                await delete_sandbox(environment, target)
            else:
                if phase == "quiesce":
                    # Watch the original request through handoff. A second
                    # suspend could hide a lost request or race reconnection.
                    await environment.wait_for_environment(target, is_stopped, timeout_s=BOUND_SECONDS)
                    successor = await _sandbox_owner(cluster, name)
                    assert successor.startswith(WORKLOAD + "-")
                    assert successor != previous
                    await environment.delete_environment(target)
                await environment.wait_for_environment_removal(target, timeout_s=BOUND_SECONDS)
            await delete_sandbox(environment, other)
