"""Runtime-proxy and gateway recovery scenarios for live Sessions and code-mode cells."""

import asyncio
import json
import re
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Literal
from uuid import uuid4

import grpc
import httpx
import pytest
from google.protobuf.json_format import ParseDict

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.grpc.calls import ServiceError
from agentplane.history_service.api.history import history_service_pb2
from agentplane.native.codex.testing import responses_sse
from agentplane.native.codex.testing.requests import ResponsesRequest
from agentplane.proto import event_pb2, session_pb2
from agentplane.sampler.api import sampler_admin_pb2
from agentplane.system_tests.deployment import mcp_servers
from agentplane.system_tests.driver.action_requests import action_request, assert_echoed_result, decide_pending_action
from agentplane.system_tests.driver.central_sampler import MODEL, CentralStack, central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.containerd_task import stopped_container_task
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.identity import get_identity
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session import (
    assert_projected_ready_for_input,
    assert_single_command_settlement,
    create_exact_codex_session,
    get_sampler_session,
    read_thread_entities,
    start_codex_turn,
    submit_exact_input,
    wait_for_execution_progress,
    wait_for_folded_turn,
    wait_for_setup,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ModelRequest, ShellCall, Text, ToolOutput
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def _started_gateway_roll_process(
    deployed: CentralStack, session_id: str, marker: str = "gateway-roll-marker"
) -> tuple[int, str, str]:
    stream = deployed.sampler_admin.FollowEvents(
        sampler_admin_pb2.FollowEventsRequest(session_id=session_id), timeout=10
    )
    cursor = 0
    process_ids = []
    initialize_intents: set[str] = set()
    native_session_ids = []
    async for frame in stream:
        cursor = frame.entry.cursor
        event = frame.entry.event
        if not event.HasField("boundary_record"):
            continue
        boundary = event.boundary_record
        if boundary.boundary != "executor" or boundary.fragment_count != 1:
            continue
        payload = json.loads(boundary.payload)
        if boundary.direction == "dispatch" and payload.get("method") == "initialize":
            initialize_intents.add(boundary.correlation_id)
        elif (
            boundary.direction == "result"
            and boundary.correlation_id in initialize_intents
            and payload.get("outcome") == "completed"
        ):
            native_session_ids.append(payload["execution_session_id"])
        elif (
            boundary.direction == "dispatch"
            and payload.get("method") == "process/start"
            and marker in json.dumps(payload.get("params"))
        ):
            process_ids.append(payload["params"]["processId"])
    (process_id,) = process_ids
    assert native_session_ids, "the original native executor session was not journaled"
    return cursor, process_id, native_session_ids[-1]


async def _assert_original_native_session_resumed(
    deployed: CentralStack, session_id: str, after_cursor: int, native_session_id: str, *, timeout_s: float | None = 10
) -> None:
    """Require a successful resume of the original native session after Gateway recovery."""
    stream = deployed.sampler_admin.FollowEvents(
        sampler_admin_pb2.FollowEventsRequest(session_id=session_id, after_cursor=after_cursor, follow=True),
        timeout=timeout_s,
    )
    resumed_intents: set[str] = set()
    try:
        async for frame in stream:
            event = frame.entry.event
            if not event.HasField("boundary_record"):
                continue
            boundary = event.boundary_record
            if boundary.boundary != "executor" or boundary.fragment_count != 1:
                continue
            payload = json.loads(boundary.payload)
            if boundary.direction == "dispatch" and payload.get("method") == "initialize":
                if payload.get("resume_session_id") == native_session_id:
                    resumed_intents.add(boundary.correlation_id)
            elif (
                boundary.direction == "result"
                and boundary.correlation_id in resumed_intents
                and payload.get("outcome") == "completed"
                and payload.get("execution_session_id") == native_session_id
            ):
                return
    finally:
        stream.cancel()
    pytest.fail(f"original native executor session {native_session_id} was not successfully resumed")


async def _assert_replacement_native_session_started(
    deployed: CentralStack, session_id: str, after_cursor: int, original_session_id: str
) -> str:
    stream = deployed.sampler_admin.FollowEvents(
        sampler_admin_pb2.FollowEventsRequest(session_id=session_id, after_cursor=after_cursor, follow=True), timeout=10
    )
    initialize_intents: set[str] = set()
    async for frame in stream:
        event = frame.entry.event
        if not event.HasField("boundary_record"):
            continue
        boundary = event.boundary_record
        if boundary.boundary != "executor" or boundary.fragment_count != 1:
            continue
        payload = json.loads(boundary.payload)
        new_session_id = payload.get("execution_session_id")
        if boundary.direction == "dispatch" and payload.get("method") == "initialize":
            initialize_intents.add(boundary.correlation_id)
        elif (
            boundary.direction == "result"
            and boundary.correlation_id in initialize_intents
            and payload.get("outcome") == "completed"
            and isinstance(new_session_id, str)
            and new_session_id
            and new_session_id != original_session_id
        ):
            return new_session_id
    pytest.fail(f"no replacement native executor session followed {original_session_id}")


async def _sandbox_executor_pod(cluster: Cluster, sandbox: str) -> tuple[str, str]:
    pods = json.loads(
        await cluster.kubectl("get", "pods", "-l", f"agentplane.allegedly.works/sandbox={sandbox}", "-o", "json")
    )["items"]
    (pod,) = [item for item in pods if not item["metadata"].get("deletionTimestamp")]
    return pod["metadata"]["name"], pod["metadata"]["uid"]


_EXEC_SERVER_PROCESS_SCRIPT = """
mode="$1"
for process in /proc/[0-9]*; do
  args=$(tr '\\000' ' ' < "$process/cmdline" 2>/dev/null) || continue
  case "$args" in
    "/run/agentplane/environment/bin/agentplane-execution-service serve --listen "*)
      pid="${process##*/}"
      set -- $(cat "$process/stat")
      shift 21
      started="$1"
      if [ "$mode" = kill ]; then kill -KILL "$pid"; fi
      printf '%s:%s\\n' "$pid" "$started"
      exit 0
      ;;
  esac
done
exit 1
"""


async def _exec_server_process(cluster: Cluster, pod: str, mode: str) -> str:
    return await cluster.exec(
        pod, "/bin/sh", "-c", _EXEC_SERVER_PROCESS_SCRIPT, "--", mode, container="codex-executor", timeout_s=10
    )


async def _wait_for_executor_dispatch_after(
    deployed: CentralStack, session_id: str, cursor: int, process_id: str, call_id: str = "read-live-process"
) -> str:
    """Follow the model cell into its delegated write_stdin and blocking process read."""
    stream = deployed.sampler_admin.FollowEvents(
        sampler_admin_pb2.FollowEventsRequest(session_id=session_id, after_cursor=cursor, follow=True), timeout=30
    )
    model_cell_sent = False
    delegated_read = False
    try:
        async for frame in stream:
            event = frame.entry.event
            if not event.HasField("boundary_record"):
                continue
            boundary = event.boundary_record
            if boundary.fragment_count != 1:
                continue
            payload = json.loads(boundary.payload)
            if boundary.boundary == "javascript" and boundary.direction == "send":
                model_cell_sent |= f'"tool_call_id":"{call_id}"' in json.dumps(payload, separators=(",", ":"))
            elif boundary.boundary == "tool" and boundary.direction == "dispatch" and model_cell_sent:
                delegated_read |= payload.get("tool_name", {}).get("name") == "write_stdin" and bool(
                    payload.get("cell_id")
                )
            elif (
                boundary.boundary == "executor"
                and boundary.direction == "dispatch"
                and delegated_read
                and payload.get("method") == "process/read"
                and payload.get("params", {}).get("processId") == process_id
                and payload.get("params", {}).get("waitMs", 0) > 0
            ):
                correlation_id = boundary.correlation_id
                assert isinstance(correlation_id, str)
                return correlation_id
        raise TimeoutError("the live process read never reached the executor")
    finally:
        stream.cancel()


async def follow_code_mode_cell(
    model: CodexModel, request: ModelRequest[ResponsesRequest], call_id: str, *, timeout_s: float
) -> tuple[ModelRequest[ResponsesRequest], str, str, ToolOutput]:
    """Wait for the same running code-mode cell; never reissue its executor operation."""
    output_blocks: list[str] = []
    visible_blocks: list[str] = []
    followed_call_ids = {call_id}
    waits = 0
    try:
        async with asyncio.timeout(timeout_s):
            while True:
                matching_outputs = [output for output in request.tool_outputs if output.call_id == call_id]
                code_outputs = [
                    output
                    for output in matching_outputs
                    if output.blocks
                    and output.blocks[0].startswith(("Script running", "Script completed", "Script failed"))
                ]
                assert code_outputs, f"no code-mode result for {call_id}: {matching_outputs}"
                output = code_outputs[-1]
                output_blocks.extend(output.blocks)
                visible_blocks.extend(
                    [
                        request.system_text,
                        *request.user_texts,
                        *(
                            block
                            for item in request.tool_outputs
                            if item.call_id in followed_call_ids
                            for block in item.blocks
                        ),
                    ]
                )
                running = re.search(r"^Script running with cell ID (\S+)", "\n".join(output.blocks), re.MULTILINE)
                if running is None:
                    return request, "\n".join(output_blocks), "\n".join(visible_blocks), output
                waits += 1
                wait_call_id = f"{call_id}-wait-{waits}"
                followed_call_ids.add(wait_call_id)
                async with request._exchange as exchange:
                    await exchange.send(
                        *responses_sse.response_stream(
                            [
                                responses_sse.FunctionCall(
                                    wait_call_id, "wait", {"cell_id": running[1], "yield_time_ms": 10000}
                                )
                            ],
                            model=MODEL,
                        ).events
                    )
                request = await model.request()
                call_id = wait_call_id
    except TimeoutError:
        pytest.fail(f"original code-mode cell still running after {timeout_s}s and {waits} waits: {output_blocks[-2:]}")


def _code_mode_shell_stdout(output: ToolOutput) -> str:
    """Separate the code-mode script status from the ShellCall's emitted stdout."""
    assert output.blocks, output
    assert output.blocks[0].startswith("Script completed\n"), output
    return "".join(output.blocks[1:])


async def _wait_for_failed_proxy_resume(
    deployed: CentralStack, session_id: str, after_cursor: int, read_call_id: str
) -> int:
    """A failed resume in retained History proves its preceding event prefix is complete."""
    resume_intents: set[str] = set()
    read_cell_result = None
    cursor = after_cursor
    async with asyncio.timeout(15):
        while True:
            page = await deployed.history.read_session_events(session_id, after_cursor=cursor, limit=1000)
            for entry in page.entries:
                cursor = entry.cursor
                event = entry.event
                if not event.HasField("boundary_record"):
                    continue
                boundary = event.boundary_record
                if boundary.fragment_count != 1:
                    continue
                payload = json.loads(boundary.payload)
                if boundary.boundary == "cell" and boundary.direction == "result":
                    if payload.get("call_id") == read_call_id:
                        read_cell_result = payload
                    continue
                if boundary.boundary != "executor":
                    continue
                if boundary.direction == "dispatch" and payload.get("method") == "initialize":
                    if payload.get("resume_session_id"):
                        resume_intents.add(boundary.correlation_id)
                elif (
                    boundary.direction == "result"
                    and boundary.correlation_id in resume_intents
                    and payload.get("method") == "initialize"
                    and payload.get("transport_error")
                ):
                    assert read_cell_result is None, (
                        "the model-facing process read returned before the verified failed Runtime proxy resume: "
                        + json.dumps(read_cell_result)
                    )
                    return entry.cursor
            await asyncio.sleep(0.1)


async def _wait_for_active_history_through(deployed: CentralStack, session_id: str, cursor: int) -> int:
    """Require user-facing History to project the failed resume before the Runtime proxy returns."""
    async with asyncio.timeout(10):
        while True:
            try:
                summary = await deployed.history.get_session_summary(session_id)
            except ServiceError as error:
                if error.code != grpc.StatusCode.NOT_FOUND:
                    raise
            else:
                if summary.folded_through >= cursor:
                    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
                    entities = await read_thread_entities(deployed, session_id)
                    (view,) = [entity.view_state for entity in entities.entities if entity.HasField("view_state")]
                    assert view.operational.status == history_service_pb2.THREAD_FEED_STATUS_ACTIVE, view
                    return summary.folded_through
            await asyncio.sleep(0.1)


async def _wait_for_cell_result_in_history(
    deployed: CentralStack, session_id: str, after_cursor: int, call_id: str
) -> int:
    """Wait for the failed cell to settle while the Gateway is still unavailable."""
    cursor = after_cursor
    async with asyncio.timeout(180):
        while True:
            page = await deployed.history.read_session_events(session_id, after_cursor=cursor, limit=1000)
            for entry in page.entries:
                cursor = entry.cursor
                event = entry.event
                if not event.HasField("boundary_record"):
                    continue
                boundary = event.boundary_record
                if boundary.boundary != "cell" or boundary.direction != "result" or boundary.fragment_count != 1:
                    continue
                payload = json.loads(boundary.payload)
                if not str(payload.get("call_id", "")).startswith(call_id):
                    continue
                if any("Script failed" in item.get("text", "") for item in payload.get("output", [])):
                    return entry.cursor
            await asyncio.sleep(0.1)


@asynccontextmanager
async def _stopped_runtime_proxy_process(
    cluster: Cluster, pod: dict[str, object], crictl_command: tuple[str, ...]
) -> AsyncIterator[None]:
    """Stop the exact Runtime proxy until its Pod is terminating, then kill it without graceful cleanup."""
    metadata = pod["metadata"]
    assert isinstance(metadata, dict)
    current = json.loads(await cluster.kubectl("get", "pod", metadata["name"], "-o", "json"))
    assert current["metadata"]["uid"] == metadata["uid"], current["metadata"]
    (container,) = [status for status in current["status"]["containerStatuses"] if status["name"] == "environments"]
    container_id = container["containerID"].removeprefix("containerd://")
    assert container_id, container
    assert container_id != container["containerID"], container
    async with stopped_container_task(
        crictl_command,
        container_id,
        executable="sandbox-controller",
        evidence=undeclared_outputs_dir() / "runtime-proxy-crash-process.json",
        evidence_context={"pod": metadata, "container": container},
    ):
        yield


async def _roll_runtime_proxy_for_session(
    cluster: Cluster,
    deployed: CentralStack,
    *,
    failed_resume_after: tuple[str, int, str] | None = None,
    kill_native_server: bool = False,
    abrupt: bool = False,
    crictl_command: tuple[str, ...] | None = None,
    wait_for_read_failure: CodexModel | None = None,
) -> tuple[float, str, str, tuple[str, str, str] | None, tuple[ModelRequest[ResponsesRequest], str, str] | None]:
    """Replace only the disposable k3s Runtime proxy, proving an actual service outage."""
    old_pods = json.loads(
        await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=environments", "-o", "json")
    )["items"]
    (old_pod,) = [pod for pod in old_pods if not pod["metadata"].get("deletionTimestamp")]
    old_uid = old_pod["metadata"]["uid"]
    killed_native: tuple[str, str, str] | None = None
    read_failure = None
    if abrupt:
        assert crictl_command is not None
    try:
        if abrupt:
            assert crictl_command is not None
            (undeclared_outputs_dir() / "runtime-proxy-crash-before.json").write_text(
                json.dumps(old_pod, indent=2) + "\n"
            )
            # SIGSTOP prevents cleanup while deletion removes this Pod from kubelet's desired set.
            async with _stopped_runtime_proxy_process(cluster, old_pod, crictl_command):
                await cluster.kubectl("scale", "deployment/environments", "--replicas=0")
                await cluster.kubectl(
                    "wait",
                    f"pod/{old_pod['metadata']['name']}",
                    "--for=jsonpath={.metadata.deletionTimestamp}",
                    "--timeout=15s",
                )
                terminating_pod = json.loads(
                    await cluster.kubectl("get", "pod", old_pod["metadata"]["name"], "-o", "json")
                )
                (undeclared_outputs_dir() / "runtime-proxy-crash-terminating.json").write_text(
                    json.dumps(terminating_pod, indent=2) + "\n"
                )
        else:
            await cluster.kubectl("scale", "deployment/environments", "--replicas=0")
        await cluster.kubectl("wait", f"pod/{old_pod['metadata']['name']}", "--for=delete", "--timeout=45s")
        proxy_slices = json.loads(
            await cluster.kubectl(
                "get", "endpointslices", "-l", "kubernetes.io/service-name=environments", "-o", "json"
            )
        )["items"]
        assert not any(
            endpoint.get("conditions", {}).get("ready", True)
            for item in proxy_slices
            for endpoint in item.get("endpoints") or []
        ), "Runtime proxy Service retained a ready endpoint after its only Pod was deleted"
        unavailable_started = asyncio.get_running_loop().time()
        if failed_resume_after is not None:
            session_id, _, read_call_id = failed_resume_after
            failed_resume_cursor = await _wait_for_failed_proxy_resume(deployed, *failed_resume_after)
            folded_through = await _wait_for_active_history_through(deployed, session_id, failed_resume_cursor)
            (undeclared_outputs_dir() / f"central-sampler-proxy-outage-{read_call_id}.json").write_text(
                json.dumps(
                    {
                        "session_id": session_id,
                        "failed_resume_cursor": failed_resume_cursor,
                        "history_folded_through_while_proxy_down": folded_through,
                        "proxy_ready_endpoints": 0,
                    },
                    indent=2,
                )
                + "\n"
            )
        if kill_native_server:
            executor_pod, executor_pod_uid = await _sandbox_executor_pod(cluster, deployed.sandbox)
            old_process = await _exec_server_process(cluster, executor_pod, "kill")
            killed_native = (executor_pod, executor_pod_uid, old_process)
        if wait_for_read_failure is not None:
            assert failed_resume_after is not None
            session_id, initial_cursor, read_call_id = failed_resume_after
            request = await asyncio.wait_for(wait_for_read_failure.request(), timeout=45)
            request, read_text, visible, _ = await follow_code_mode_cell(
                wait_for_read_failure, request, read_call_id, timeout_s=180
            )
            read_failure = request, read_text, visible
            assert "Script failed" in read_failure[1], read_failure[1]
            result_cursor = await _wait_for_cell_result_in_history(deployed, session_id, initial_cursor, read_call_id)
            await _wait_for_active_history_through(deployed, session_id, result_cursor)
    finally:
        await cluster.kubectl("scale", "deployment/environments", "--replicas=1")
        await cluster.kubectl("rollout", "status", "deployment/environments", "--timeout=120s")
    new_pods = json.loads(
        await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=environments", "-o", "json")
    )["items"]
    (new_pod,) = [pod for pod in new_pods if not pod["metadata"].get("deletionTimestamp")]
    new_uid = new_pod["metadata"]["uid"]
    assert new_uid != old_uid
    async with asyncio.timeout(45):
        while True:
            slices = json.loads(
                await cluster.kubectl(
                    "get", "endpointslices", "-l", "kubernetes.io/service-name=environments", "-o", "json"
                )
            )["items"]
            if any(
                endpoint.get("conditions", {}).get("ready")
                and new_pod["status"]["podIP"] in endpoint.get("addresses", [])
                for item in slices
                for endpoint in item.get("endpoints") or []
            ):
                outage_seconds = asyncio.get_running_loop().time() - unavailable_started
                break
            await asyncio.sleep(0.2)
    return (outage_seconds, old_uid, new_uid, killed_native, read_failure)


async def _send_single_exec_cell(request: ModelRequest[ResponsesRequest], *, call_id: str, source: str) -> None:
    """Send exactly one code-mode cell without waiting for its continuation."""
    async with request._exchange as exchange:
        await exchange.send(
            *responses_sse.response_stream([responses_sse.CustomToolCall(call_id, "exec", source)], model=MODEL).events
        )


async def _start_gateway_process(
    model: CodexModel,
    request: ModelRequest[ResponsesRequest],
    *,
    call_id: str,
    command: str,
    process_handle: str,
    result_expression: str,
) -> ModelRequest[ResponsesRequest]:
    await _send_single_exec_cell(
        request,
        call_id=call_id,
        source=_gateway_process_start_cell(
            command=command, process_handle=process_handle, yield_time_ms=1000, result_expression=result_expression
        ),
    )
    request = await asyncio.wait_for(model.request(), timeout=30)
    outputs = [output for output in request.tool_outputs if output.call_id == call_id]
    assert len(outputs) == 1, request.tool_outputs
    started = json.loads(_code_mode_shell_stdout(outputs[0]))
    assert isinstance(started, dict), started
    assert type(started.get("session_id")) is int, started
    return request


def _gateway_process_start_cell(
    *, command: str, process_handle: str, yield_time_ms: int, result_expression: str
) -> str:
    """Build the code-mode cell that starts and retains a Gateway test process."""
    return (
        f"const started = await tools.exec_command({{cmd: {json.dumps(command)}, yield_time_ms: {yield_time_ms}}});\n"
        'if (started.session_id === undefined) throw new Error("process was not left running");\n'
        f"store({json.dumps(process_handle)}, started.session_id);\n"
        f"text(JSON.stringify({result_expression}));"
    )


def _gateway_process_read_cell(*, process_handle: str, expected_output: str | None = None) -> str:
    """Read the retained handle, observing final exit when the scenario requires it."""
    source = (
        f"const handle = load({json.dumps(process_handle)});\n"
        "const result = await tools.write_stdin({session_id: handle, yield_time_ms: 30000});\n"
        "text(JSON.stringify({handle, result}));\n"
    )
    if expected_output is not None:
        source += (
            f"if (!result.output.includes({json.dumps(expected_output)})) "
            'throw new Error("the original read did not return the expected output");\n'
            "if (result.session_id !== undefined) {\n"
            '  if (result.session_id !== handle) throw new Error("the original process handle changed");\n'
            "  const terminal = await tools.write_stdin({session_id: handle, yield_time_ms: 30000});\n"
            "  text(JSON.stringify({handle, terminal}));\n"
            '  if (terminal.session_id !== undefined) throw new Error("the original process did not close");\n'
            "}\n"
        )
    return source


async def gateway_roll_keeps_live_central_read_and_turn(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor
) -> None:
    """A real Gateway outage interrupts process/read, then the same call and turn finish."""
    session_id, first_command, second_command = str(uuid4()), str(uuid4()), str(uuid4())
    async with central_stack(cluster, template=executor.template) as deployed:
        model, request = await start_codex_turn(
            deployed,
            scripted,
            session_id,
            cwd=executor.cwd,
            command_id=first_command,
            text="Start a process, wait for its result, and report the single side effect.",
        )
        assert request.native.client_metadata.session_id == session_id
        executor_pod, executor_pod_uid = await _sandbox_executor_pod(cluster, deployed.sandbox)
        # A fixed sleep can let the process exit and its retained handle expire during the outage.
        release_marker = f".gateway-roll-release-{session_id}"
        command = (
            "printf 'once\\n' >> gateway-roll-marker; "
            f"while [ ! -f {release_marker} ]; do sleep 0.2; done; "
            "printf 'finished\\n'"
        )
        request = await _start_gateway_process(
            model,
            request,
            call_id="start-live-process",
            command=command,
            process_handle="gateway-roll-handle",
            result_expression="{session_id: started.session_id, output: started.output}",
        )
        assert request.native.client_metadata.session_id == session_id
        await wait_for_execution_progress(
            deployed, session_id, event_pb2.ExecutionProgress.KIND_PROCESS, event_pb2.ExecutionProgress.PHASE_RUNNING
        )
        cursor, process_id, native_session_id = await _started_gateway_roll_process(deployed, session_id)
        await _send_single_exec_cell(
            request,
            call_id="read-live-process",
            source=_gateway_process_read_cell(process_handle="gateway-roll-handle", expected_output="finished\n"),
        )
        read_intent = await _wait_for_executor_dispatch_after(deployed, session_id, cursor, process_id)
        (
            outage_seconds,
            old_gateway_uid,
            new_gateway_uid,
            killed_native,
            read_failure,
        ) = await _roll_runtime_proxy_for_session(
            cluster, deployed, failed_resume_after=(session_id, cursor, "read-live-process")
        )
        assert killed_native is None
        assert read_failure is None

        async def release_after_resume() -> None:
            await _assert_original_native_session_resumed(
                deployed, session_id, cursor, native_session_id, timeout_s=None
            )
            assert await _sandbox_executor_pod(cluster, deployed.sandbox) == (executor_pod, executor_pod_uid)
            await cluster.exec(executor_pod, "touch", f"{executor.cwd}/{release_marker}", container="codex-executor")

        # Kubernetes readiness can precede the sampler's real reconnect. Wait for it
        # within the original read's deadlines before letting the process exit.
        async with asyncio.TaskGroup() as recovery:
            recovery.create_task(release_after_resume())
            request = await asyncio.wait_for(model.request(), timeout=45)
            assert request.native.client_metadata.session_id == session_id
            request, read_text, _, _ = await follow_code_mode_cell(model, request, "read-live-process", timeout_s=140)
            assert "Script completed" in read_text, read_text
            assert "finished\\n" in read_text, "the original in-flight read did not return process output: " + read_text
            assert '"exit_code":0' in read_text, "the original process did not exit successfully: " + read_text
        await _assert_original_native_session_resumed(deployed, session_id, cursor, native_session_id)
        await model.reply(request, ShellCall("verify-once", "cat gateway-roll-marker"))
        request = await asyncio.wait_for(model.request(), timeout=30)
        (marker_output,) = [output for output in request.tool_outputs if output.call_id == "verify-once"]
        marker_text = _code_mode_shell_stdout(marker_output)
        assert marker_text == "once\n", f"the executor mutation was replayed or lost: {marker_text}"
        await model.reply(request, Text("The running process finished after the Gateway recovered; marker: once."))
        await wait_for_turn_status(deployed, session_id, first_command, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_folded_turn(deployed, session_id, first_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await submit_exact_input(
            deployed, session_id, command_id=second_command, text="Confirm the Session still accepts another input."
        )
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert any("Confirm the Session still accepts" in text for text in request.user_texts)
        await model.reply(request, Text("The same Session accepted the next input."))
        await wait_for_turn_status(deployed, session_id, second_command, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_folded_turn(deployed, session_id, second_command)
        await assert_projected_ready_for_input(deployed, session_id)
        snapshot = await get_sampler_session(deployed, session_id)
        assert not snapshot.blocked
        entities = await read_thread_entities(deployed, session_id)
        for command_id in (first_command, second_command):
            assert any(
                entity.HasField("confirmed_input") and command_id in entity.confirmed_input.origin_command_ids
                for entity in entities.entities
            ), f"History did not project input {command_id}"
        (undeclared_outputs_dir() / "central-sampler-gateway-roll.json").write_text(
            json.dumps(
                {
                    "session_id": session_id,
                    "first_command_id": first_command,
                    "second_command_id": second_command,
                    "old_gateway_uid": old_gateway_uid,
                    "new_gateway_uid": new_gateway_uid,
                    "original_process_id": process_id,
                    "original_native_session_id": native_session_id,
                    "in_flight_read_intent": read_intent,
                    "outage_seconds": outage_seconds,
                    "read_output": read_text,
                    "marker_output": marker_text,
                },
                indent=2,
            )
            + "\n"
        )


async def _service_endpoint_addresses(
    cluster: Cluster, service: str, *, condition: Literal["ready", "serving"]
) -> set[str]:
    slices = json.loads(
        await cluster.kubectl("get", "endpointslices", "-l", f"kubernetes.io/service-name={service}", "-o", "json")
    )["items"]
    return {
        address
        for item in slices
        for endpoint in item.get("endpoints") or []
        if (endpoint.get("conditions") or {}).get(condition) is True
        for address in endpoint.get("addresses") or []
    }


async def _wait_for_service_ready_endpoints(cluster: Cluster, service: str, *, available: bool) -> set[str]:
    # With no ready endpoint, kube-proxy still routes to terminating ones that serve, so a Service is
    # down only once none serves.
    async with asyncio.timeout(120):
        while True:
            addresses = await _service_endpoint_addresses(
                cluster, service, condition="ready" if available else "serving"
            )
            if bool(addresses) == available:
                return addresses
            await asyncio.sleep(0.2)


async def _ready_pod_uids(cluster: Cluster, component: str) -> set[str]:
    pods = json.loads(await cluster.kubectl("get", "pods", "-l", f"app.kubernetes.io/name={component}", "-o", "json"))[
        "items"
    ]
    ready = [
        pod
        for pod in pods
        if not pod["metadata"].get("deletionTimestamp")
        and any(
            condition.get("type") == "Ready" and condition.get("status") == "True"
            for condition in pod.get("status", {}).get("conditions", [])
        )
    ]
    assert ready, f"no ready Pods for {component}"
    return {pod["metadata"]["uid"] for pod in ready}


async def _assert_central_components_unchanged(
    cluster: Cluster, deployed: CentralStack, pod_uids: dict[str, set[str]]
) -> None:
    for component, expected in pod_uids.items():
        assert await _ready_pod_uids(cluster, component) == expected, f"{component} changed during History outage"
    ready = await _service_endpoint_addresses(cluster, "sessions", condition="ready")
    assert ready, "Sessions Service lost all ready endpoints during the History outage"
    await deployed.runner.list_sessions(expected_incarnation_uid=deployed.incarnation_uid)


async def _check_deployed_history_endpoint_recovery(cluster: Cluster, deployed: CentralStack, session_id: str) -> None:
    """Scale only History down and check Kubernetes routes the authenticated reader to its replacement."""
    before = await deployed.history.get_session_summary(session_id)
    await _wait_for_service_ready_endpoints(cluster, "history-service", available=True)
    component_pods = {
        component: await _ready_pod_uids(cluster, component) for component in ("app", "central-sampler", "sessions")
    }
    history_deployment = json.loads(await cluster.kubectl("get", "deployment", "history-service", "-o", "json"))
    history_replicas = int(history_deployment["spec"].get("replicas", 1))
    assert history_replicas > 0, history_deployment
    try:
        await cluster.kubectl("scale", "deployment/history-service", "--replicas=0")
        await _wait_for_service_ready_endpoints(cluster, "history-service", available=False)
        async with deployed.history.new_client() as history_probe:
            history_probe.request_timeout_s = 2
            with pytest.raises((ServiceError, TimeoutError)) as unavailable:
                await history_probe.get_session_summary(session_id)
            if isinstance(unavailable.value, ServiceError):
                assert unavailable.value.code == grpc.StatusCode.UNAVAILABLE, unavailable.value
        await _assert_central_components_unchanged(cluster, deployed, component_pods)
    finally:
        await cluster.kubectl("scale", "deployment/history-service", f"--replicas={history_replicas}")
        await cluster.kubectl("rollout", "status", "deployment/history-service", "--timeout=120s")

    await _wait_for_service_ready_endpoints(cluster, "history-service", available=True)
    async with asyncio.timeout(15):
        while True:
            try:
                recovered = await deployed.history.get_session_summary(session_id)
                break
            except ServiceError as error:
                if error.code != grpc.StatusCode.UNAVAILABLE:
                    raise
                await asyncio.sleep(0.1)
    assert recovered.committed_cursor >= before.committed_cursor, recovered
    assert recovered.folded_through >= before.folded_through, recovered
    await _assert_central_components_unchanged(cluster, deployed, component_pods)


async def _pending_action_by_message(operator_bff: httpx.AsyncClient, message: str) -> action_service_pb2.ActionRequest:
    async with asyncio.timeout(15):
        while True:
            response = await operator_bff.get(
                "/upstream/actions/v1/action-requests", params={"state": "ACTION_STATE_DECISION_PENDING"}
            )
            assert response.status_code == 200
            requests = ParseDict(response.json(), action_service_pb2.ListActionRequestsResponse())
            matches = [
                request
                for request in requests.action_requests
                if (argument := request.arguments.fields.get("message")) is not None
                and argument.string_value == message
            ]
            if matches:
                assert len(matches) == 1, matches
                return matches[0]
            await asyncio.sleep(0.1)


async def delegated_action_wait_keeps_code_mode_live(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor, operator_bff: httpx.AsyncClient
) -> None:
    """An Identity-backed central Session waits on a real Action while another cell runs."""
    session_id, command_id = str(uuid4()), str(uuid4())
    message = f"central-sampler-action-{uuid4()}"
    async with central_stack(cluster, template=executor.template) as deployed:
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)
        await create_exact_codex_session(deployed, session_id, cwd=executor.cwd, setup_script=":\n")
        await submit_exact_input(
            deployed, session_id, command_id=command_id, text="Call the echo Action and report its result."
        )
        await wait_for_setup(deployed, session_id)
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert request.native.client_metadata.session_id == session_id
        action_cell = (
            '// @exec: {"yield_time_ms": 1}\n'
            "const result = await tools.test_everything__echo({message: "
            + json.dumps(message)
            + "});\ntext(JSON.stringify(result));"
        )
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [responses_sse.CustomToolCall("submit-echo", "exec", action_cell)], model=MODEL
                ).events
            )
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert request.native.client_metadata.session_id == session_id
        running = next(output for output in request.tool_outputs if output.call_id == "submit-echo")
        assert any(block.startswith("Script running with cell ID ") for block in running.blocks), running.blocks

        pending = await _pending_action_by_message(operator_bff, message)
        assert pending.state == action_service_pb2.ACTION_STATE_DECISION_PENDING
        assert pending.action.group == mcp_servers.EVERYTHING_GROUP
        assert pending.action.name == mcp_servers.ECHO
        assert pending.arguments.fields["message"].string_value == message

        concurrent_cell = 'text("concurrent cell completed while the Action waits");'
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [responses_sse.CustomToolCall("concurrent-cell", "exec", concurrent_cell)], model=MODEL
                ).events
            )
        request = await asyncio.wait_for(model.request(), timeout=30)
        concurrent = next(output for output in request.tool_outputs if output.call_id == "concurrent-cell")
        assert any(block.startswith("Script completed") for block in concurrent.blocks), concurrent.blocks
        assert "concurrent cell completed while the Action waits" in "\n".join(concurrent.blocks)
        pending = await _pending_action_by_message(operator_bff, message)
        assert pending.state == action_service_pb2.ACTION_STATE_DECISION_PENDING

        identity = await get_identity(cluster, deployed.sandbox)

        def assert_attribution(receipt: action_service_pb2.ActionRequest) -> None:
            assert receipt.HasField("caller_identity")
            assert receipt.caller_identity == identity
            assert receipt.WhichOneof("provenance") == "session_provenance"
            assert receipt.session_provenance.session_id == session_id
            assert receipt.delegating_actor.WhichOneof("actor") == "service_spiffe_id"
            assert receipt.delegating_actor.service_spiffe_id == "spiffe://agentplane/central-sampler"

        assert_attribution(pending)
        await decide_pending_action(operator_bff, pending.id, action_service_pb2.VERDICT_ALLOW)

        request, action_text, _, action_output = await follow_code_mode_cell(
            model, request, "submit-echo", timeout_s=120
        )
        assert "Script completed" in action_text, action_text
        assert message in action_text, action_text
        assert "Script completed" in "\n".join(action_output.blocks), action_output
        await model.reply(request, Text("The echo Action completed."))
        await wait_for_turn_status(deployed, session_id, command_id, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_folded_turn(deployed, session_id, command_id)

        terminal_response = await operator_bff.get(f"/upstream/actions/v1/action-requests/{pending.id}")
        assert terminal_response.status_code == 200
        terminal = action_request(terminal_response)
        assert terminal.state == action_service_pb2.ACTION_STATE_SUCCEEDED
        assert terminal.execution.state == action_service_pb2.EXECUTION_STATE_SUCCEEDED
        assert_attribution(terminal)
        assert terminal.arguments.fields["message"].string_value == message
        assert_echoed_result(terminal.execution.result, message)
        await _check_deployed_history_endpoint_recovery(cluster, deployed, session_id)


async def _wait_for_action_policy_readiness(cluster: Cluster) -> None:
    deployment = json.loads(await cluster.kubectl("get", "deployment/actions", "-o", "json"))
    (actions,) = [
        container
        for container in deployment["spec"]["template"]["spec"]["containers"]
        if container["name"] == "actions"
    ]
    probe = actions["readinessProbe"]["exec"]["command"]
    last_error: RuntimeError | TimeoutError | None = None
    try:
        async with asyncio.timeout(20):
            while True:
                try:
                    await cluster.exec("deployment/actions", *probe, container="actions", timeout_s=5)
                    return
                except (RuntimeError, TimeoutError) as error:
                    last_error = error
                    await asyncio.sleep(0.25)
    except TimeoutError:
        raise TimeoutError("Action Service policy watches did not recover after the Gateway crash") from last_error


async def gateway_crash_settles_live_central_read_and_accepts_next_input(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor, crictl_command: tuple[str, ...]
) -> None:
    """A killed Gateway leaves its Lease held; the active read still settles truthfully."""
    session_id, first_command, second_command = str(uuid4()), str(uuid4()), str(uuid4())
    async with central_stack(cluster, template=executor.template) as deployed:
        model, request = await start_codex_turn(
            deployed,
            scripted,
            session_id,
            cwd=executor.cwd,
            command_id=first_command,
            text="Keep one process running across an abrupt Gateway crash.",
        )
        request = await _start_gateway_process(
            model,
            request,
            call_id="start-crash-process",
            command="printf 'once\\n' >> gateway-crash-marker; sleep 90",
            process_handle="gateway-crash-handle",
            result_expression="started",
        )
        cursor, process_id, native_session_id = await _started_gateway_roll_process(
            deployed, session_id, "gateway-crash-marker"
        )
        await _send_single_exec_cell(
            request,
            call_id="read-crash-process",
            source=_gateway_process_read_cell(process_handle="gateway-crash-handle"),
        )
        await _wait_for_executor_dispatch_after(deployed, session_id, cursor, process_id, "read-crash-process")
        _, _, _, killed_native, read_failure = await _roll_runtime_proxy_for_session(
            cluster,
            deployed,
            failed_resume_after=(session_id, cursor, "read-crash-process"),
            abrupt=True,
            crictl_command=crictl_command,
        )
        assert killed_native is None
        assert read_failure is None
        request = await asyncio.wait_for(model.request(), timeout=45)
        request, read_text, visible, _ = await follow_code_mode_cell(
            model, request, "read-crash-process", timeout_s=140
        )
        if f'retained exec-server session "{native_session_id}" was definitively lost' in visible:
            assert "no mutation was replayed" in visible, visible
            await _assert_replacement_native_session_started(deployed, session_id, cursor, native_session_id)
        else:
            assert "Script completed" in read_text, read_text
            await _assert_original_native_session_resumed(deployed, session_id, cursor, native_session_id)
        # The marker cell separately needs the Action catalog. Probe its current policy view
        # before sending that command because the Pod's Ready condition can lag a lost watch.
        await _wait_for_action_policy_readiness(cluster)
        await model.reply(request, ShellCall("verify-crash-once", "cat gateway-crash-marker"))
        request = await asyncio.wait_for(model.request(), timeout=30)
        (marker_output,) = [output for output in request.tool_outputs if output.call_id == "verify-crash-once"]
        assert _code_mode_shell_stdout(marker_output) == "once\n", marker_output
        await model.reply(request, Text("The Gateway crash did not repeat the process mutation."))
        await wait_for_folded_turn(deployed, session_id, first_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await submit_exact_input(
            deployed,
            session_id,
            command_id=second_command,
            text="Confirm this Session accepts input after the Gateway crash.",
        )
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert any("after the Gateway crash" in text for text in request.user_texts)
        await model.reply(request, Text("The next input completed after the Gateway crash."))
        await wait_for_folded_turn(deployed, session_id, second_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await assert_single_command_settlement(deployed, session_id, first_command, second_command)


async def _assert_budget_probe_not_dispatched(
    deployed: CentralStack, session_id: str, after_cursor: int, call_id: str
) -> int:
    failed_resume = await _wait_for_failed_proxy_resume(deployed, session_id, after_cursor, call_id)
    settled = await _wait_for_cell_result_in_history(deployed, session_id, after_cursor, call_id)
    assert failed_resume < settled
    cursor = after_cursor
    while cursor < settled:
        page = await deployed.history.read_session_events(session_id, after_cursor=cursor, limit=1000)
        assert page.entries, "the journal lost the verified probe settlement"
        for entry in page.entries:
            cursor = entry.cursor
            if cursor >= settled:
                assert cursor == settled, "the journal skipped the verified probe settlement"
                return settled
            event = entry.event
            if not event.HasField("boundary_record"):
                continue
            boundary = event.boundary_record
            if boundary.boundary != "executor" or boundary.direction != "dispatch":
                continue
            assert boundary.fragment_count == 1, "cannot rule out a process start in a fragmented executor dispatch"
            assert json.loads(boundary.payload).get("method") != "process/start", boundary
    pytest.fail("the journal skipped the verified probe settlement")


async def gateway_retry_exhaustion_reports_unknown_and_accepts_next_input(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor
) -> None:
    """An outage beyond the resume budget settles the read without blocking History or input."""
    session_id, first_command, second_command = str(uuid4()), str(uuid4()), str(uuid4())
    async with central_stack(cluster, template=executor.template) as deployed:
        model, request = await start_codex_turn(
            deployed,
            scripted,
            session_id,
            cwd=executor.cwd,
            command_id=first_command,
            text="Wait for one process through a sustained Gateway outage and report any uncertain outcome.",
        )
        request = await _start_gateway_process(
            model,
            request,
            call_id="start-budget-process",
            command="printf 'once\\n' >> gateway-budget-marker; sleep 300",
            process_handle="gateway-budget-handle",
            result_expression="started",
        )
        cursor, process_id, native_session_id = await _started_gateway_roll_process(
            deployed, session_id, "gateway-budget-marker"
        )
        await _send_single_exec_cell(
            request,
            call_id="read-budget-process",
            source=_gateway_process_read_cell(process_handle="gateway-budget-handle"),
        )
        await _wait_for_executor_dispatch_after(deployed, session_id, cursor, process_id, "read-budget-process")
        _, _, _, killed_native, read_failure = await _roll_runtime_proxy_for_session(
            cluster,
            deployed,
            failed_resume_after=(session_id, cursor, "read-budget-process"),
            wait_for_read_failure=model,
        )
        assert killed_native is None
        assert read_failure is not None
        request, read_text, visible = read_failure
        assert "Script failed" in read_text, read_text
        assert "executor session resume retry budget exhausted" in visible, visible
        assert "remote effect outcome is unknown" in visible, visible
        assert "mutation was not replayed" in visible, visible

        async def read_marker(
            request: ModelRequest[ResponsesRequest], call_id: str
        ) -> tuple[ModelRequest[ResponsesRequest], str, str, ToolOutput]:
            await model.reply(request, ShellCall(call_id, "cat gateway-budget-marker"))
            request = await asyncio.wait_for(model.request(), timeout=45)
            # Follow this exact cell until it settles, including after it yields.
            return await follow_code_mode_cell(model, request, call_id, timeout_s=140)

        probe_cursor = await _wait_for_cell_result_in_history(deployed, session_id, cursor, "read-budget-process")
        request, _, probe_visible, probe_output = await read_marker(request, "probe-budget-session")
        probe_text = "\n".join(probe_output.blocks)
        if probe_text.startswith("Script failed\n") and "executor session resume retry budget exhausted" in probe_text:
            assert "was not dispatched" in probe_text, probe_text
            assert "remote effect outcome is unknown" in probe_text, probe_text
            assert "mutation was not replayed" in probe_text, probe_text
            # EndpointSlice readiness can precede the sampler's ability to connect to the
            # Runtime proxy. Prove the old probe never started a process before making a
            # fresh, read-only observation through a verified reachable Sandbox.
            probe_cursor = await _assert_budget_probe_not_dispatched(
                deployed, session_id, probe_cursor, "probe-budget-session"
            )
            await deployed.wait_for_runner(deployed.incarnation_uid)
            request, _, probe_visible, probe_output = await read_marker(request, "probe-ready-budget-session")
        probe_text = "\n".join(probe_output.blocks)
        lost_native_session = "was definitively lost" in probe_text
        if lost_native_session:
            assert probe_text.startswith("Script failed\n"), probe_text
            assert f'retained exec-server session "{native_session_id}" was definitively lost' in probe_text, probe_text
            assert "was not dispatched" in probe_text, probe_text
            assert "no mutation was replayed" in probe_text, probe_text
            # The durable notice can precede settlement under an earlier wait call ID,
            # or arrive as a developer/user message instead of a tool output.
            notice_text = next(
                (
                    line
                    for line in probe_visible.splitlines()
                    if line.startswith("The retained exec-server session was definitively lost.")
                ),
                "",
            )
            assert notice_text, probe_visible
            assert "no mutation was replayed" in notice_text, notice_text
            await _assert_replacement_native_session_started(deployed, session_id, probe_cursor, native_session_id)
            await model.reply(request, ShellCall("verify-budget-once", "cat gateway-budget-marker"))
            request = await asyncio.wait_for(model.request(), timeout=30)
            (marker_output,) = [output for output in request.tool_outputs if output.call_id == "verify-budget-once"]
        else:
            marker_output = probe_output
        assert _code_mode_shell_stdout(marker_output) == "once\n", marker_output
        if not lost_native_session:
            await _assert_original_native_session_resumed(deployed, session_id, probe_cursor, native_session_id)
        await model.reply(request, Text("The uncertain read did not replay the process mutation."))
        await wait_for_folded_turn(deployed, session_id, first_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await submit_exact_input(
            deployed,
            session_id,
            command_id=second_command,
            text="Confirm this Session accepts input after retry exhaustion.",
        )
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert any("after retry exhaustion" in text for text in request.user_texts)
        await model.reply(request, Text("The next input completed after retry exhaustion."))
        await wait_for_folded_turn(deployed, session_id, second_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await assert_single_command_settlement(deployed, session_id, first_command, second_command)


async def gateway_outage_restarts_exec_server_then_notifies_model(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor
) -> None:
    """An in-flight read loses its native server during Gateway outage and the model sees the loss."""
    session_id, first_command, second_command = str(uuid4()), str(uuid4()), str(uuid4())
    async with central_stack(cluster, template=executor.template) as deployed:
        model, request = await start_codex_turn(
            deployed,
            scripted,
            session_id,
            cwd=executor.cwd,
            command_id=first_command,
            text="Start one long-running process and continue this turn after any executor disruption.",
        )
        request = await _start_gateway_process(
            model,
            request,
            call_id="start-expiring-process",
            command="printf 'once\\n' >> gateway-loss-marker; sleep 120",
            process_handle="gateway-loss-handle",
            result_expression="started",
        )
        await wait_for_execution_progress(
            deployed, session_id, event_pb2.ExecutionProgress.KIND_PROCESS, event_pb2.ExecutionProgress.PHASE_RUNNING
        )
        cursor, process_id, original_native_session_id = await _started_gateway_roll_process(
            deployed, session_id, "gateway-loss-marker"
        )
        await _send_single_exec_cell(
            request,
            call_id="read-expiring-process",
            source=_gateway_process_read_cell(process_handle="gateway-loss-handle"),
        )
        read_intent = await _wait_for_executor_dispatch_after(
            deployed, session_id, cursor, process_id, "read-expiring-process"
        )
        (
            outage_seconds,
            old_gateway_uid,
            new_gateway_uid,
            killed_native,
            read_failure,
        ) = await _roll_runtime_proxy_for_session(
            cluster,
            deployed,
            failed_resume_after=(session_id, cursor, "read-expiring-process"),
            kill_native_server=True,
        )
        assert killed_native is not None
        assert read_failure is None
        executor_pod, executor_pod_uid, old_exec_server = killed_native
        request = await asyncio.wait_for(model.request(), timeout=45)
        request, read_text, visible, _ = await follow_code_mode_cell(
            model, request, "read-expiring-process", timeout_s=140
        )
        assert "retained exec-server session was definitively lost" in visible, visible
        assert "no mutation was replayed" in visible, visible
        await model.reply(
            request,
            ShellCall("continue-on-fresh-session", "printf 'fresh\\n' >> gateway-loss-marker; cat gateway-loss-marker"),
        )
        request = await asyncio.wait_for(model.request(), timeout=30)
        (fresh_output,) = [output for output in request.tool_outputs if output.call_id == "continue-on-fresh-session"]
        fresh_text = _code_mode_shell_stdout(fresh_output)
        assert fresh_text == "once\nfresh\n", fresh_text
        replacement_native_session_id = await _assert_replacement_native_session_started(
            deployed, session_id, cursor, original_native_session_id
        )
        current_executor_pod, current_executor_pod_uid = await _sandbox_executor_pod(cluster, deployed.sandbox)
        assert (current_executor_pod, current_executor_pod_uid) == (executor_pod, executor_pod_uid)
        async with asyncio.timeout(15):
            while True:
                try:
                    replacement_exec_server = await _exec_server_process(cluster, executor_pod, "inspect")
                except RuntimeError:
                    await asyncio.sleep(0.1)
                    continue
                if replacement_exec_server != old_exec_server:
                    break
                await asyncio.sleep(0.1)
        await model.reply(request, Text("The new executor continued without replaying the old operation."))
        await wait_for_turn_status(deployed, session_id, first_command, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_folded_turn(deployed, session_id, first_command)
        await assert_projected_ready_for_input(deployed, session_id)
        await submit_exact_input(
            deployed,
            session_id,
            command_id=second_command,
            text="Confirm the replacement executor left this Session able to accept another input.",
        )
        request = await asyncio.wait_for(model.request(), timeout=30)
        assert any("Confirm the replacement executor" in text for text in request.user_texts)
        await model.reply(request, Text("The replacement executor Session accepted the next input."))
        await wait_for_turn_status(deployed, session_id, second_command, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_folded_turn(deployed, session_id, second_command)
        await assert_projected_ready_for_input(deployed, session_id)
        (undeclared_outputs_dir() / "central-sampler-gateway-native-loss.json").write_text(
            json.dumps(
                {
                    "session_id": session_id,
                    "old_gateway_uid": old_gateway_uid,
                    "new_gateway_uid": new_gateway_uid,
                    "outage_seconds": outage_seconds,
                    "executor_pod_uid": executor_pod_uid,
                    "original_process_id": process_id,
                    "original_native_session_id": original_native_session_id,
                    "replacement_native_session_id": replacement_native_session_id,
                    "old_exec_server_process": old_exec_server,
                    "replacement_exec_server_process": replacement_exec_server,
                    "in_flight_read_intent": read_intent,
                    "in_flight_read_output": read_text,
                    "model_visible_notice": visible,
                    "fresh_output": fresh_text,
                },
                indent=2,
            )
            + "\n"
        )
