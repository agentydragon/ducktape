"""The deployed deletion fence, including a command already routed to the old Runtime."""

# gazelle:include_dep @pypi//protobuf

import asyncio
import json
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from pathlib import Path
from uuid import uuid4

import grpc
import pytest
from kubernetes_asyncio import client as k8s
from tenacity import AsyncRetrying, retry_if_exception, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.environments.v1 import environment_service_pb2
from agentplane.grpc.calls import ServiceError, dial
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.history_service.api.history import history_service_pb2, history_service_pb2_grpc
from agentplane.proto import identity_pb2, session_pb2
from agentplane.session_dispatcher import api
from agentplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2, session_dispatcher_pb2_grpc
from agentplane.system_tests.driver.cleanup_diagnostics import capture_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_operations import session_until
from agentplane.system_tests.driver.dispatcher_transport import forward, service_caller
from agentplane.system_tests.driver.environment_transport import (
    ENVIRONMENT_PORT,
    EnvironmentServiceClient,
    is_ready,
    record_status,
)
from agentplane.system_tests.driver.identity import LAUNCH_DEFAULT_POLICY_SETS, identity_ref, scenario_identity
from agentplane.system_tests.driver.native_auth import NATIVE_CLIENT_NAME, NATIVE_CLIENT_SVID_SECRET
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, POD_TEMPLATE, SANDBOX_READY_SECONDS
from agentplane.system_tests.driver.sandbox_cleanup import delete_sandbox
from agentplane.system_tests.driver.sandbox_diagnostics import container_mount_sources
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.testing.scripted_model import Text
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

DELETE_SECONDS = 300


def _retry_list_sessions_poll_error(error: BaseException) -> bool:
    """Retry an unsettled snapshot or a transient failure from the read-only poll."""
    return isinstance(error, AssertionError) or (
        isinstance(error, grpc.aio.AioRpcError) and error.code() == grpc.StatusCode.UNAVAILABLE
    )


async def _list_hosted_sessions(
    runner: harness_host_pb2_grpc.HarnessHostStub, metadata: tuple[tuple[str, str], ...]
) -> harness_host_pb2.ListSessionsResponse:
    call = runner.ListSessions(harness_host_pb2.ListSessionsRequest(), metadata=metadata, timeout=15)
    headers = await call.initial_metadata()
    if await call.code() == grpc.StatusCode.OK:
        versions = [value for name, value in headers if name == "x-agentplane-harness-host-session-version"]
        if versions != ["1"]:
            raise RuntimeError(f"Unsupported HarnessHost session status version: {versions}")
    return await call


@asynccontextmanager
async def _sandbox(
    cluster: Cluster, environment: EnvironmentServiceClient, name: str, policies: list[str]
) -> AsyncIterator[tuple[identity_pb2.EnvironmentTarget, identity_pb2.Identity]]:
    """Yield the Sandbox and the exact Identity it runs as."""
    # A replacement Sandbox of the same name gets its own Identity.
    async with (
        scenario_identity(cluster, f"{name}-{uuid4().hex[:6]}", policies) as identity,
        _sandbox_as(environment, name, identity_ref(identity)) as target,
    ):
        yield target, identity_ref(identity)


@asynccontextmanager
async def _sandbox_as(
    environment: EnvironmentServiceClient, name: str, identity: identity_pb2.Identity, *, store_uid: str = ""
) -> AsyncIterator[identity_pb2.EnvironmentTarget]:
    target = await environment.create_environment(
        environment_service_pb2.CreateEnvironmentRequest(
            name=name, template=POD_TEMPLATE, acting_identity_uid=identity.uid, harness_store_uid=store_uid
        )
    )
    try:
        await environment.wait_for_environment(target, is_ready, timeout_s=SANDBOX_READY_SECONDS)
        yield target
    finally:
        try:
            current = await environment.get_environment(target)
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise
        else:
            # The scenario deletes the running Sandbox itself; cleanup only waits for that deletion.
            if current.observed_state.HasField("deletion_requested_at"):
                await environment.wait_for_environment_removal(target, timeout_s=DELETE_SECONDS)
            else:
                await delete_sandbox(environment, target)


@asynccontextmanager
async def _retain_quiesced_pod(cluster: Cluster, name: str, uid: str, artifact: Path) -> AsyncIterator[None]:
    """Keep the receiver alive after QUIESCED without changing controller or Runtime behavior."""
    policy = f"systest-retain-{uuid4().hex[:12]}"

    async def capture_policy() -> None:
        value = await cluster.kubectl("get", "validatingadmissionpolicy", policy, "-o", "json")
        (artifact / "retention-policy.json").write_text(value)

    async with cluster.api_client() as client:
        pods = k8s.CoreV1Api(client)
        # With a DeleteOptions body, the body owns dryRun; a query-only dryRun can delete the Pod.
        options = k8s.V1DeleteOptions(dry_run=["All"], preconditions=k8s.V1Preconditions(uid=uid))
        # Establish that the same dry-run delete succeeds before the admission policy exists.
        await pods.delete_namespaced_pod(name, cluster.namespace, body=options)
        assert (await pods.read_namespaced_pod(name, cluster.namespace)).metadata.uid == uid
        try:
            await cluster.kubectl(
                "create",
                "-f",
                "-",
                body={
                    "apiVersion": "v1",
                    "kind": "List",
                    "items": [
                        {
                            "apiVersion": "admissionregistration.k8s.io/v1",
                            "kind": "ValidatingAdmissionPolicy",
                            "metadata": {"name": policy},
                            "spec": {
                                "failurePolicy": "Fail",
                                "matchConstraints": {
                                    "resourceRules": [
                                        {
                                            "apiGroups": [""],
                                            "apiVersions": ["v1"],
                                            "operations": ["DELETE"],
                                            "resources": ["pods"],
                                        }
                                    ]
                                },
                                "validations": [
                                    {"expression": f"oldObject.metadata.uid != '{uid}'", "reason": "Forbidden"}
                                ],
                            },
                        },
                        {
                            "apiVersion": "admissionregistration.k8s.io/v1",
                            "kind": "ValidatingAdmissionPolicyBinding",
                            "metadata": {"name": policy},
                            "spec": {"policyName": policy, "validationActions": ["Deny"]},
                        },
                    ],
                },
            )
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
            ):
                with attempt:
                    refusal = None
                    try:
                        await pods.delete_namespaced_pod(name, cluster.namespace, body=options)
                    except k8s.ApiException as error:
                        if error.body is None:
                            raise
                        refusal = {"status": error.status, "body": json.loads(error.body)}
                    (artifact / "retention-dry-run.json").write_text(json.dumps(refusal, indent=2))
                    if refusal is not None and refusal["status"] != 403:
                        raise RuntimeError(f"Unexpected Pod retention result: {refusal}")
                    assert refusal is not None
                    break
            await capture_policy()
            checked = json.loads((artifact / "retention-policy.json").read_text())
            assert not checked.get("status", {}).get("typeChecking", {}).get("expressionWarnings", [])
            # An evaluation error must not turn the test's UID-specific hold into a blanket denial.
            (unrelated,) = (
                await pods.list_namespaced_pod(cluster.namespace, label_selector="app.kubernetes.io/name=sessions")
            ).items
            await pods.delete_namespaced_pod(
                unrelated.metadata.name,
                cluster.namespace,
                body=k8s.V1DeleteOptions(
                    dry_run=["All"], preconditions=k8s.V1Preconditions(uid=unrelated.metadata.uid)
                ),
            )
            assert (
                await pods.read_namespaced_pod(unrelated.metadata.name, cluster.namespace)
            ).metadata.uid == unrelated.metadata.uid
            yield
        except Exception as error:
            await capture_without_masking(error, capture_policy)
            raise
        finally:
            await cluster.kubectl(
                "delete",
                f"validatingadmissionpolicybinding/{policy}",
                f"validatingadmissionpolicy/{policy}",
                "--ignore-not-found=true",
            )


async def _read_recovered_history(
    history: history_service_pb2_grpc.HistoryServiceAsyncStub, session: str
) -> tuple[int, dict[str, int], set[str]]:
    cursor = 0
    commands: dict[str, int] = {}
    completed_turns: set[str] = set()
    while True:
        page = await history.ReadSessionEvents(
            history_service_pb2.ReadSessionEventsRequest(session_id=session, after_cursor=cursor, limit=1000),
            timeout=15,
        )
        for entry in page.entries:
            if entry.event.HasField("command_admitted"):
                command = entry.event.command_admitted.command.command_id
                assert command not in commands
                commands[command] = entry.origin.placement_generation
        completed_turns.update(
            entry.event.turn_completed.turn_id for entry in page.entries if entry.event.HasField("turn_completed")
        )
        if len(page.entries) < 1000:
            return page.last_cursor, commands, completed_turns
        cursor = page.entries[-1].cursor


def _metadata(uid: str) -> tuple[tuple[str, str], ...]:
    return ((api.ENVIRONMENT_UID_HEADER, uid),)


async def deployed_session_command_cannot_cross_deletion(
    crictl_command: tuple[str, ...], cluster: Cluster, scripted: ScriptedUpstream
) -> None:
    artifact = undeclared_outputs_dir() / "session-deletion"
    artifact.mkdir()
    app, _, _ = await service_caller(cluster, NATIVE_CLIENT_NAME, certificate_secret=NATIVE_CLIENT_SVID_SECRET)
    gateway, _, _ = await service_caller(cluster, "sessions", certificate_secret="sessions-client-workload-tls")
    name = f"systest-deletion-{uuid4().hex[:8]}"
    session, positive, delayed, observed, probe_session = (str(uuid4()) for _ in range(5))
    evidence: dict[str, object] = {"sandbox": name, "session": session, "delayed_command": delayed, "passed": False}

    def persist() -> None:
        (artifact / "evidence.json").write_text(json.dumps(evidence, indent=2) + "\n")

    persist()
    async with AsyncExitStack() as stack:
        await stack.enter_async_context(scripted.case_scope())
        environment = await stack.enter_async_context(native_environment_client(cluster))
        store_uid = str(uuid4())
        await environment.unary(
            environment.stub.CreateVolume,
            environment_service_pb2.CreateVolumeRequest(
                uid=store_uid,
                purpose="HarnessStore",
                layout="DirectoryTree",
                storage_class="local-path",
                capacity_bytes=10 << 30,
            ),
        )

        async def release_store() -> None:
            async with asyncio.timeout(DELETE_SECONDS):
                while True:
                    try:
                        await environment.unary(
                            environment.stub.DeleteVolume, environment_service_pb2.DeleteVolumeRequest(uid=store_uid)
                        )
                        return
                    except ServiceError as error:
                        if error.code != grpc.StatusCode.UNAVAILABLE:
                            raise
                        await asyncio.sleep(1)

        stack.push_async_callback(release_store)
        identity = identity_ref(
            await stack.enter_async_context(scenario_identity(cluster, name, list(LAUNCH_DEFAULT_POLICY_SETS)))
        )
        sandbox = await stack.enter_async_context(_sandbox_as(environment, name, identity, store_uid=store_uid))
        uid = sandbox.uid
        spec = environment_session_spec(
            name,
            uid,
            harness=session_pb2.HARNESS_CODEX,
            model="chatgpt-sub/oai-responses/gpt-6-luna",
            cwd="/state/workspaces/work",
        )
        target = await stack.enter_async_context(forward(cluster))
        channel = await stack.enter_async_context(
            dial(
                target,
                channel_credentials=app.channel_credentials,
                server_name=f"sessions.{cluster.namespace}.svc.cluster.local",
            )
        )
        runtime_target = await stack.enter_async_context(
            forward(cluster, "service/runtime-gateway", remote_port=ENVIRONMENT_PORT)
        )
        runtime_channel = await stack.enter_async_context(
            dial(
                runtime_target,
                channel_credentials=gateway.channel_credentials,
                server_name=f"runtime-gateway.{cluster.namespace}.svc.cluster.local",
            )
        )
        dispatcher: session_dispatcher_pb2_grpc.SessionDispatcherAsyncStub = (
            session_dispatcher_pb2_grpc.SessionDispatcherStub(channel)
        )
        runner: harness_host_pb2_grpc.HarnessHostStub = harness_host_pb2_grpc.HarnessHostStub(runtime_channel)
        metadata = _metadata(uid)
        await dispatcher.CreateSession(
            session_dispatcher_pb2.CreateSessionRequest(session_id=session, spec=spec, identity=identity), timeout=15
        )
        await session_until(
            dispatcher,
            session,
            lambda row: row.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_ACCEPTED,
        )
        admitted = await runner.SubmitInput(
            harness_host_pb2.SubmitInputRequest(
                session_id=session, command_id=positive, text="Keep this test turn active until deletion."
            ),
            metadata=metadata,
            timeout=15,
        )
        assert admitted.admission.event.command_admitted.command.command_id == positive
        incarnation = record_status(await environment.get_environment(sandbox))["incarnation"]

        async def capture_runtime() -> None:
            async with asyncio.timeout(30):
                pod = await cluster.kubectl("get", "pod", incarnation["name"], "-o", "json")
                (artifact / "pod.json").write_text(pod)
                log = await cluster.kubectl("logs", incarnation["name"], "-c", ENVIRONMENT_RUNTIME_CONTAINER)
                (artifact / "runtime.log").write_text(log)

        model = scripted.model(incarnation["name"], session_pb2.HARNESS_CODEX)
        try:
            async with asyncio.timeout(120):
                await model.hold(await model.request())
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(30),
                wait=wait_fixed(0.1),
                retry=retry_if_exception(_retry_list_sessions_poll_error),
            ):
                with attempt:
                    snapshot = await _list_hosted_sessions(runner, metadata)
                    active = next((item for item in snapshot.sessions if item.session_id == session), None)
                    assert active is not None
                    assert active.active_turn_id
                    turn_id = active.active_turn_id
        except Exception as error:
            await capture_without_masking(error, capture_runtime)
            raise
        evidence["active_turn_before_deletion"] = turn_id
        persist()

        # Stop History before the first turn completes. Wait for the Pod to
        # disappear so even a previously established Push cannot flush the seal.
        deployment = await cluster.get_object("deployment", "history-service")
        replicas = int(deployment["spec"].get("replicas", 1))
        assert replicas > 0

        async def restart_history() -> None:
            await cluster.kubectl("scale", "deployment/history-service", f"--replicas={replicas}")
            await cluster.wait_for_rollout("deployment/history-service")

        outage = await stack.enter_async_context(AsyncExitStack())
        outage.push_async_callback(restart_history)
        selector = ",".join(f"{key}={value}" for key, value in deployment["spec"]["selector"]["matchLabels"].items())
        await cluster.kubectl("scale", "deployment/history-service", "--replicas=0")
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(90), wait=wait_fixed(0.5), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                assert not await cluster.kubectl("get", "pods", "-l", selector, "-o", "name")

        sources = await container_mount_sources(crictl_command, cluster, incarnation["name"], artifact)
        gate = sources["/state"] / "deletion-test-admission"
        # The test Runtime creates this directory as its own UID before serving any requests.
        if not gate.is_dir():
            await capture_runtime()
            raise AssertionError("The Sandbox is not running the deletion-test Runtime")
        gate_stat = gate.stat()
        evidence["gate_owner"] = {"uid": gate_stat.st_uid, "gid": gate_stat.st_gid, "mode": oct(gate_stat.st_mode)}
        persist()
        (gate / "command").write_text(delayed)
        call = runner.InterruptTurn(
            harness_host_pb2.InterruptTurnRequest(session_id=session, command_id=delayed, turn_id=turn_id),
            metadata=metadata,
            timeout=180,
        )

        try:
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(120), wait=wait_fixed(0.05), retry=retry_if_exception_type(AssertionError)
            ):
                with attempt:
                    if call.done():
                        await call
                        raise RuntimeError("Command completed before the admission gate was entered")
                    entered = gate / "entered"
                    assert await asyncio.to_thread(entered.exists), entered
                    assert await asyncio.to_thread(entered.read_text) == delayed
            assert not call.done()
            evidence.update({"sandbox_uid": uid, "pod_uid": incarnation["uid"], "routed_before_deletion": True})
            persist()
            async with _retain_quiesced_pod(cluster, incarnation["name"], incarnation["uid"], artifact):
                # EnvironmentService deletes a Sandbox once it reports Suspended, which the controller does on
                # reading the suspension, while the Runtime still runs and seals.
                await environment.suspend_environment(sandbox)
                await environment.wait_for_environment(
                    sandbox,
                    lambda view: view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED,
                    timeout_s=30,
                )
                assert not call.done()
                await environment.delete_environment(sandbox)
                evidence["deleted_while_held"] = True
                # A new mutation is refused while the earlier call stays held.
                async for attempt in AsyncRetrying(
                    stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
                ):
                    with attempt:
                        with pytest.raises(grpc.aio.AioRpcError) as refused:
                            await runner.ChangeReasoningEffort(
                                harness_host_pb2.ChangeReasoningEffortRequest(
                                    session_id=probe_session, command_id=observed, effort="low"
                                ),
                                metadata=metadata,
                                timeout=15,
                            )
                        assert refused.value.code() == grpc.StatusCode.UNAVAILABLE
                evidence["proxy_observed_deletion"] = True
                quiesced = await environment.wait_for_environment(
                    sandbox,
                    lambda view: (
                        view.observed_state.HasField("deletion_requested_at")
                        and record_status(view).get("quiescedIncarnation") == incarnation["uid"]
                    ),
                    timeout_s=90,
                )
                quiesced_status = record_status(quiesced)
                (artifact / "quiesced-sandbox-status.json").write_text(json.dumps(quiesced_status, indent=2) + "\n")
                pod = json.loads(await cluster.kubectl("get", "pod", incarnation["name"], "-o", "json"))
                assert pod["metadata"]["uid"] == incarnation["uid"]
                assert not pod["metadata"].get("deletionTimestamp")
                assert not (gate / "result").exists()
                evidence["quiesced_before_release"] = {"sandbox_uid": uid, "status": quiesced_status}
                persist()
                (gate / "release").touch()
                with pytest.raises(grpc.aio.AioRpcError) as refused:
                    await call
                evidence["delayed_rpc_code"] = refused.value.code().name
                evidence["delayed_rpc_details"] = refused.value.details()
                result = gate / "result"
                async for attempt in AsyncRetrying(
                    stop=stop_after_delay(15), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
                ):
                    with attempt:
                        assert result.exists()
                        assert result.read_text() == "FailedPrecondition"
                evidence["runtime_handler_result"] = result.read_text()
                evidence["runtime_handler_details"] = (gate / "details").read_text()
                persist()
                assert evidence["runtime_handler_details"] == "journal is sealed", evidence
                # Withdrawal can close the gateway connection before Runtime returns the rejection.
                assert refused.value.code() in {
                    grpc.StatusCode.FAILED_PRECONDITION,
                    grpc.StatusCode.UNAVAILABLE,
                    grpc.StatusCode.CANCELLED,
                }, refused.value
        except Exception as error:
            await capture_without_masking(error, capture_runtime)
            raise
        finally:
            (gate / "release").touch()
            call.cancel()
        # Removing the policy lets the unmodified controller finish deleting the old environment.
        await environment.wait_for_environment_removal(sandbox, timeout_s=DELETE_SECONDS)
        await cluster.kubectl("wait", f"pod/{incarnation['name']}", "--for=delete", "--timeout=120s")
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(120), wait=wait_fixed(0.1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                retained = await dispatcher.GetSession(
                    session_dispatcher_pb2.GetSessionRequest(session_id=session), timeout=15
                )
                assert (
                    retained.session.status.required_environment
                    == session_dispatcher_pb2.SessionStatus.REQUIRED_ENVIRONMENT_DELETED
                )
        assert retained.session.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_ACCEPTED
        assert retained.session.placement.environment_hosted.environment.uid == uid
        retry = await dispatcher.CreateSession(
            session_dispatcher_pb2.CreateSessionRequest(session_id=session, spec=spec, identity=identity), timeout=15
        )
        assert retry.session == retained.session
        evidence["retained_session_after_environment_deletion"] = True
        persist()
        replacement_target, replacement_identity = await stack.enter_async_context(
            _sandbox(cluster, environment, name, list(LAUNCH_DEFAULT_POLICY_SETS))
        )
        replacement = replacement_target.uid
        assert replacement != uid
        replacement_session = str(uuid4())
        replacement_spec = session_pb2.SessionSpec()
        replacement_spec.CopyFrom(spec)
        replacement_spec.placement.environment_hosted.environment.uid = replacement
        # A replacement Environment can host a new Session, but cannot adopt the old one.
        await dispatcher.CreateSession(
            session_dispatcher_pb2.CreateSessionRequest(
                session_id=replacement_session, spec=replacement_spec, identity=replacement_identity
            ),
            timeout=15,
        )
        replacement_metadata = _metadata(replacement)
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(120), wait=wait_fixed(0.1), retry=retry_if_exception(_retry_list_sessions_poll_error)
        ):
            with attempt:
                sessions = await _list_hosted_sessions(runner, replacement_metadata)
                assert replacement_session in {item.session_id for item in sessions.sessions}
        replacement_admitted = await runner.ChangeReasoningEffort(
            harness_host_pb2.ChangeReasoningEffortRequest(
                session_id=replacement_session, command_id=str(uuid4()), effort="low"
            ),
            metadata=replacement_metadata,
            timeout=15,
        )
        assert replacement_admitted.admission.event.HasField("command_admitted")
        # This RPC has no Session ID: UNAVAILABLE proves UID routing refused the request, even if
        # an installation retains old Sessions across a name replacement.
        with pytest.raises(grpc.aio.AioRpcError) as stale_read:
            await _list_hosted_sessions(runner, metadata)
        assert stale_read.value.code() == grpc.StatusCode.UNAVAILABLE
        # Preserve the delayed call's payload and old UID; it must not reach this healthy replacement.
        with pytest.raises(grpc.aio.AioRpcError) as stale:
            await runner.InterruptTurn(
                harness_host_pb2.InterruptTurnRequest(session_id=session, command_id=delayed, turn_id=turn_id),
                metadata=metadata,
                timeout=15,
            )
        assert stale.value.code() == grpc.StatusCode.UNAVAILABLE
        held = str(uuid4())
        queued = await dispatcher.SubmitInput(
            session_dispatcher_pb2.SubmitInputRequest(
                session_id=session, command_id=held, text="Continue the retained conversation."
            ),
            timeout=15,
        )
        assert queued.dispatch.state == session_dispatcher_pb2.DELIVERY_STATE_QUEUED_IN_DISPATCHER
        attach = session_dispatcher_pb2.AttachSessionRequest(
            session_id=session,
            expected_generation=retained.session.placement_generation,
            destination=session_pb2.ExactEnvironment(name=name, uid=replacement),
        )
        with pytest.raises(grpc.aio.AioRpcError) as mismatch:
            await dispatcher.AttachSession(attach, timeout=15)
        assert mismatch.value.code() == grpc.StatusCode.FAILED_PRECONDITION
        destination = await stack.enter_async_context(
            _sandbox_as(environment, name + "-next", identity, store_uid=store_uid)
        )
        attach.destination.name = destination.name
        attach.destination.uid = destination.uid
        for _ in range(2):
            # The Dispatcher inventory may still lag the Environment ready watch.
            async with asyncio.timeout(60):
                while True:
                    try:
                        restored = await dispatcher.AttachSession(attach, timeout=30)
                        break
                    except grpc.aio.AioRpcError as error:
                        waiting = (
                            error.code() == grpc.StatusCode.FAILED_PRECONDITION
                            and error.details() == "destination is not ready"
                        )
                        if not waiting and error.code() != grpc.StatusCode.UNAVAILABLE:
                            raise
                        await asyncio.sleep(1)
            assert restored.session.session_id == session
            assert restored.session.placement_generation == attach.expected_generation + 1
            assert restored.session.placement.environment_hosted.environment == attach.destination
        async with asyncio.timeout(120):
            while True:
                receipt = await dispatcher.GetDispatch(
                    session_dispatcher_pb2.GetDispatchRequest(command_id=held), timeout=15
                )
                if receipt.dispatch.state == session_dispatcher_pb2.DELIVERY_STATE_RUNNER_ADMITTED:
                    break
                assert receipt.dispatch.state not in (
                    session_dispatcher_pb2.DELIVERY_STATE_FAILED,
                    session_dispatcher_pb2.DELIVERY_STATE_UNKNOWN,
                ), receipt
                await asyncio.sleep(1)
        successor = record_status(await environment.get_environment(destination))["incarnation"]
        resumed_model = scripted.model(successor["name"], session_pb2.HARNESS_CODEX)
        async with asyncio.timeout(90):
            request = await resumed_model.request()
            await resumed_model.reply(request, Text("Resumed the retained conversation."))
        context = "\n".join(request.user_texts)
        assert "Keep this test turn active until deletion." in context
        assert context.count("Continue the retained conversation.") == 1
        await outage.aclose()
        history_target = await stack.enter_async_context(forward(cluster, "service/history-service"))
        history_channel = await stack.enter_async_context(
            dial(
                history_target,
                channel_credentials=app.channel_credentials,
                server_name=f"history-service.{cluster.namespace}.svc.cluster.local",
            )
        )
        history: history_service_pb2_grpc.HistoryServiceAsyncStub = history_service_pb2_grpc.HistoryServiceStub(
            history_channel
        )
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(120), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError)
        ):
            with attempt:
                cursor, commands, completed = await _read_recovered_history(history, session)
                assert commands.get(positive) == attach.expected_generation
                assert commands.get(held) == attach.expected_generation + 1
                assert delayed not in commands
                assert turn_id in completed
        evidence["recovered_history_cursor"] = cursor
        for closed_id in (session, replacement_session):
            await dispatcher.CloseSession(session_dispatcher_pb2.CloseSessionRequest(session_id=closed_id), timeout=15)
        evidence.update({"replacement_uid": replacement, "stale_uid_result": "NOT_FOUND", "passed": True})
        persist()
