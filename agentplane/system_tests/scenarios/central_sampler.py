"""Dispatcher admission through a real k3s Sandbox executor to retained central-sampler History."""

import asyncio
import json
from uuid import UUID, uuid4

from agentplane.controlplane.environments.v1 import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.history_service.api.history import history_service_pb2
from agentplane.native.codex.testing import responses_sse
from agentplane.proto import event_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.central_sampler import MODEL, capture_sampler_diagnostics, central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.fixture_database import psql_command
from agentplane.system_tests.driver.native_sandbox import wait_until_running
from agentplane.system_tests.driver.sandbox import SANDBOX_READY_SECONDS
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session import (
    assert_single_command_settlement,
    create_exact_codex_session,
    read_thread_entities,
    start_codex_turn,
    submit_exact_input,
    wait_for_execution_progress,
    wait_for_history_fold,
    wait_for_setup,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import ShellCall, Text
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def pod_exec_session_rebinds_after_sandbox_suspend_resume(
    cluster: Cluster, environments: EnvironmentServiceClient, scripted: ScriptedUpstream, executor: Executor
) -> None:
    """A resident central Session continues its next requested exec on the resumed Pod."""
    session_id = str(uuid4())
    first_command_id, resumed_command_id = str(uuid4()), str(uuid4())
    cwd = executor.cwd
    async with central_stack(cluster, template=executor.template) as deployed:
        target = identity_pb2.EnvironmentTarget(
            namespace=cluster.namespace, name=deployed.sandbox, uid=deployed.sandbox_uid
        )
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)
        created = await create_exact_codex_session(deployed, session_id, cwd=cwd, setup_script=":\n")
        assert created.session.placement.central_sampler_v1.executor_environment.uid == deployed.sandbox_uid
        submitted = await submit_exact_input(
            deployed,
            session_id,
            command_id=first_command_id,
            text="Start a process that records one marker and remains running.",
        )
        assert submitted.dispatch.command_id == first_command_id
        await wait_for_setup(deployed, session_id)

        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        assert request.native.code_mode
        first_cell = (
            'const started = await tools.exec_command({cmd: "echo before-resume >> incarnation.txt; sleep 120", '
            "yield_time_ms: 1000});\n"
            'if (started.session_id === undefined) throw new Error("expected a live process handle");\n'
            'store("pre_resume_process", started.session_id);\n'
            "text(JSON.stringify({session_id: started.session_id, output: started.output}));"
        )
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [
                        responses_sse.Reasoning(
                            "I will start the pre-resume process and keep its handle.",
                            "test-opaque-pre-resume-reasoning",
                        ),
                        responses_sse.CustomToolCall("start-pre-resume-process", "exec", first_cell),
                    ],
                    model=MODEL,
                ).events
            )
        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        assert any(output.call_id == "start-pre-resume-process" for output in request.tool_outputs)
        await model.reply(request, Text("The pre-resume process is running."))
        await wait_for_turn_status(deployed, session_id, first_command_id, event_pb2.TURN_STATUS_COMPLETED)
        await wait_for_execution_progress(
            deployed, session_id, event_pb2.ExecutionProgress.KIND_PROCESS, event_pb2.ExecutionProgress.PHASE_RUNNING
        )

        previous_incarnation = deployed.incarnation_uid
        await environments.suspend_environment(target)
        async with asyncio.timeout(SANDBOX_READY_SECONDS):
            while True:
                suspended = await environments.get_environment(target)
                if (
                    suspended.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
                    and not suspended.kubernetes_diagnostics.HasField("pod")
                ):
                    break
                await asyncio.sleep(0.2)

        # Central session admission must not require or wake an executor incarnation.
        suspended_session_id = str(uuid4())
        await create_exact_codex_session(deployed, suspended_session_id, cwd=cwd, setup_script="")
        async with asyncio.timeout(30):
            while True:
                opening = await deployed.dispatcher.GetSession(
                    session_dispatcher_pb2.GetSessionRequest(session_id=suspended_session_id), timeout=10
                )
                materialization = opening.session.status.materialization
                assert materialization not in (
                    session_dispatcher_pb2.SessionStatus.MATERIALIZATION_FAILED,
                    session_dispatcher_pb2.SessionStatus.MATERIALIZATION_UNKNOWN,
                ), opening.session.status
                if materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_ACCEPTED:
                    break
                await asyncio.sleep(0.2)
        still_suspended = await environments.get_environment(target)
        assert still_suspended.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
        assert not still_suspended.kubernetes_diagnostics.HasField("pod")

        await environments.resume_environment(target)
        resumed = await wait_until_running(environments, target)
        assert resumed.uid == deployed.sandbox_uid
        assert resumed.kubernetes_diagnostics.HasField("pod")
        assert resumed.kubernetes_diagnostics.pod.uid != previous_incarnation
        # Controller readiness precedes the Gateway's independent Runtime watch. The scenario
        # requires a callable replacement before exercising the sampler's incarnation notice.
        await deployed.wait_for_runner(resumed.kubernetes_diagnostics.pod.uid)

        submitted = await submit_exact_input(
            deployed,
            session_id,
            command_id=resumed_command_id,
            text="Run a new exec command and report the marker file contents.",
        )
        assert submitted.dispatch.command_id == resumed_command_id
        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        assert "Run a new exec command" in "\n".join(request.user_texts)
        resumed_cell = (
            'const result = await tools.exec_command({cmd: "echo after-resume >> incarnation.txt; sleep 2; cat incarnation.txt", '
            "yield_time_ms: 10000});\n"
            "text(JSON.stringify({exit_code: result.exit_code, output: result.output}));"
        )
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [
                        responses_sse.Reasoning(
                            "I will run a fresh command on the resumed executor.", "test-opaque-resumed-exec-reasoning"
                        ),
                        responses_sse.CustomToolCall("run-resumed-process", "exec", resumed_cell),
                    ],
                    model=MODEL,
                ).events
            )
        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        exec_output = next(output for output in request.tool_outputs if output.call_id == "run-resumed-process")
        await model.reply(request, Text("The resumed executor retained the workspace and completed the new command."))
        terminal = await wait_for_turn_status(deployed, session_id, resumed_command_id, event_pb2.TURN_STATUS_COMPLETED)

        host_status = await deployed.sampler_session_status(session_id)
        exec_output_text = "\n".join(exec_output.blocks)
        assert exec_output_text.startswith("Script completed\n"), exec_output_text
        _, separator, result_json = exec_output_text.partition("Output:\n")
        assert separator, f"exec result omitted the output envelope: {exec_output_text!r}"
        result = json.loads(result_json.strip())
        assert result["exit_code"] == 0, result
        assert result["output"].splitlines() == ["before-resume", "after-resume"]

        summary = await wait_for_history_fold(deployed, session_id, terminal)
        assert summary.environment_uid == deployed.sandbox_uid
        retained = await deployed.history.read_session_events(session_id, limit=1000)
        (incarnation_change,) = [
            json.loads(boundary.payload)
            for entry in retained.entries
            if (boundary := entry.event.boundary_record).boundary == "executor"
            and boundary.direction == "incarnation_changed"
        ]
        assert incarnation_change["sandbox_uid"] == deployed.sandbox_uid
        assert incarnation_change["previous_incarnation_uid"] == previous_incarnation
        assert incarnation_change["replacement_incarnation_uid"] == resumed.kubernetes_diagnostics.pod.uid
        assert not host_status.central_sampler_v1.HasField("blocked"), host_status
        (undeclared_outputs_dir() / "central-sampler-pod-resume.json").write_text(
            json.dumps(
                {
                    "session_id": session_id,
                    "sandbox": deployed.sandbox,
                    "sandbox_uid": deployed.sandbox_uid,
                    "previous_incarnation_uid": previous_incarnation,
                    "resumed_incarnation_uid": resumed.kubernetes_diagnostics.pod.uid,
                    "first_command_id": first_command_id,
                    "resumed_command_id": resumed_command_id,
                    "workspace_output": result["output"],
                    "passed": True,
                },
                indent=2,
            )
            + "\n"
        )


# gazelle:include_dep @pypi//protobuf


async def sampler_roll_retains_active_turn_and_history_accepts_next_input(
    cluster: Cluster, scripted: ScriptedUpstream, executor: Executor
) -> None:
    """Lost JavaScript work is settled once before the successor continues the confirmed input."""
    session_id, command_id, next_command_id = str(uuid4()), str(uuid4()), str(uuid4())
    async with central_stack(cluster, template=executor.template) as deployed:
        model, request = await start_codex_turn(
            deployed,
            scripted,
            session_id,
            cwd=executor.cwd,
            command_id=command_id,
            text="Start an executor process and keep this turn active.",
            check_dispatch_command_id=True,
            request_timeout_s=None,
        )
        assert request.native.client_metadata.session_id == session_id
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [
                        responses_sse.CustomToolCall(
                            "sampler-roll-live-cell",
                            "exec",
                            '// @exec: {"yield_time_ms": 1}\n'
                            'let result = await tools.exec_command({cmd: "echo started >> roll-effects.txt; sleep 300", '
                            "yield_time_ms: 1});\n"
                            "while (result.session_id !== undefined) {\n"
                            "  result = await tools.write_stdin({session_id: result.session_id, yield_time_ms: 300000});\n"
                            "}\n"
                            "text(result.output);",
                        )
                    ],
                    model=MODEL,
                ).events
            )
        await wait_for_execution_progress(
            deployed, session_id, event_pb2.ExecutionProgress.KIND_CELL, event_pb2.ExecutionProgress.PHASE_LIVE
        )
        running_cursor = await wait_for_execution_progress(
            deployed, session_id, event_pb2.ExecutionProgress.KIND_PROCESS, event_pb2.ExecutionProgress.PHASE_RUNNING
        )
        continuation = await model.request()
        assert continuation.native.client_metadata.session_id == session_id
        await model.hold(continuation)

        host_status = await deployed.sampler_session_status(session_id)
        assert host_status.active_turn_id == command_id
        summary = await wait_for_history_fold(deployed, session_id, running_cursor)
        assert summary.attached.active_turn_id == command_id
        prefix = await deployed.history.read_session_events(session_id, limit=1000)
        (confirmed,) = [
            entry
            for entry in prefix.entries
            if entry.event.HasField("harness_user_message_confirmed")
            and command_id in entry.event.harness_user_message_confirmed.origin_command_ids
        ]
        (started,) = [entry for entry in prefix.entries if entry.event.HasField("turn_started")]
        assert confirmed.cursor < started.cursor
        gateway = json.loads(
            await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=sessions", "-o", "json")
        )
        gateway_uids = {pod["metadata"]["uid"] for pod in gateway["items"]}
        sampler = json.loads(await cluster.kubectl("get", "pod", deployed.sampler_pod_name, "-o", "json"))
        await capture_sampler_diagnostics(cluster)
        # An abrupt replacement loses the shared JavaScript host while the executor remains alive.
        await cluster.kubectl("delete", "pod", deployed.sampler_pod_name, "--grace-period=0", "--force", "--wait=true")
        await cluster.kubectl("rollout", "status", "deployment/central-sampler", "--timeout=120s")
        pods = json.loads(
            await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=central-sampler", "-o", "json")
        )
        (successor,) = [pod for pod in pods["items"] if not pod["metadata"].get("deletionTimestamp")]
        assert successor["metadata"]["uid"] != sampler["metadata"]["uid"]
        # End the dead owner's lease instead of sitting it out: the successor's recovery scan claims the
        # Session within a second. `postgres/lease` tests cover a lease running out on its own.
        await cluster.kubectl(
            *psql_command(
                "central_sampler",
                f"""UPDATE sampler_conversation c SET lease_until = clock_timestamp() FROM sampler_session s
                WHERE s.id = '{UUID(session_id)!s}' AND c.id = s.conversation_id""",
            )
        )
        async with asyncio.timeout(30):
            request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        await model.reply(request, Text("The sampler changed; the earlier process outcome is unknown."))
        terminal_cursor = await wait_for_turn_status(deployed, session_id, command_id, event_pb2.TURN_STATUS_COMPLETED)
        summary = await wait_for_history_fold(deployed, session_id, terminal_cursor)
        assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE
        assert not summary.attached.active_turn_id
        assert summary.last_turn_status == event_pb2.TURN_STATUS_COMPLETED
        retained = await deployed.history.read_session_events(session_id, limit=1000)
        assert list(retained.entries[: len(prefix.entries)]) == list(prefix.entries)
        assert [entry.cursor for entry in retained.entries] == sorted({entry.cursor for entry in retained.entries})
        assert len({(entry.origin.source_id, entry.origin.sequence) for entry in retained.entries}) == len(
            retained.entries
        )
        assert not [entry for entry in retained.entries if entry.event.HasField("command_failed")]
        assert len([entry for entry in retained.entries if entry.event.HasField("turn_completed")]) == 1
        loss = [
            entry
            for entry in retained.entries
            if entry.event.HasField("execution_progress")
            and entry.event.execution_progress.kind == event_pb2.ExecutionProgress.KIND_CODE_HOST_LOSS
            and entry.event.execution_progress.phase == event_pb2.ExecutionProgress.PHASE_COMMITTED
        ]
        (reconciled,) = loss
        for kind in (event_pb2.ExecutionProgress.KIND_CELL, event_pb2.ExecutionProgress.KIND_PROCESS):
            (abandoned,) = [
                entry
                for entry in retained.entries
                if entry.event.HasField("execution_progress")
                and entry.event.execution_progress.kind == kind
                and entry.event.execution_progress.phase == event_pb2.ExecutionProgress.PHASE_ABANDONED
            ]
            assert prefix.entries[-1].cursor < abandoned.cursor < reconciled.cursor < terminal_cursor

        submitted = await submit_exact_input(
            deployed,
            session_id,
            command_id=next_command_id,
            text="Read the process marker without starting the earlier command again.",
        )
        assert submitted.dispatch.command_id == next_command_id
        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        await model.reply(request, ShellCall("read-roll-effects", "cat roll-effects.txt"))
        request = await model.request()
        (output,) = [output for output in request.tool_outputs if output.call_id == "read-roll-effects"]
        output_text = "\n".join(output.blocks)
        _, separator, process_output = output_text.partition("Output:\n")
        assert separator, output_text
        assert process_output.strip() == "started", process_output
        await model.reply(request, Text("The next input completed on the same executor."))
        next_terminal = await wait_for_turn_status(
            deployed, session_id, next_command_id, event_pb2.TURN_STATUS_COMPLETED
        )
        retained = await deployed.history.read_session_events(session_id, limit=1000)
        assert retained.last_cursor >= next_terminal
        summary = await wait_for_history_fold(deployed, session_id, retained.last_cursor)
        assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE
        assert not summary.attached.active_turn_id
        assert not [entry for entry in retained.entries if entry.event.HasField("command_failed")]
        assert [
            entry.event.turn_completed.turn_id for entry in retained.entries if entry.event.HasField("turn_completed")
        ] == [command_id, next_command_id]
        for settled_command_id in (command_id, next_command_id):
            assert any(
                entry.event.HasField("harness_user_message_confirmed")
                and settled_command_id in entry.event.harness_user_message_confirmed.origin_command_ids
                for entry in retained.entries
            )
        entities = await read_thread_entities(deployed, session_id)
        assert any(
            entity.HasField("confirmed_input") and next_command_id in entity.confirmed_input.origin_command_ids
            for entity in entities.entities
        )
        await assert_single_command_settlement(deployed, session_id, command_id, next_command_id)
        host_status = await deployed.sampler_session_status(session_id)
        assert not host_status.central_sampler_v1.HasField("blocked"), host_status
        assert not host_status.active_turn_id, host_status
        assert host_status.pending_commands == 0, host_status
        assert retained.feed_state.attached.incarnation_uid == deployed.incarnation_uid
        sandbox = await deployed.environment.get_environment(
            identity_pb2.EnvironmentTarget(namespace=cluster.namespace, name=deployed.sandbox, uid=deployed.sandbox_uid)
        )
        assert sandbox.observed_state.runtime_incarnation_uid == deployed.incarnation_uid
        gateway_after = json.loads(
            await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=sessions", "-o", "json")
        )
        assert {pod["metadata"]["uid"] for pod in gateway_after["items"]} == gateway_uids
        (undeclared_outputs_dir() / "central-sampler-roll.json").write_text(
            json.dumps(
                {
                    "session_id": session_id,
                    "command_id": command_id,
                    "next_command_id": next_command_id,
                    "previous_sampler_uid": sampler["metadata"]["uid"],
                    "successor_sampler_uid": successor["metadata"]["uid"],
                    "executor_incarnation_uid": deployed.incarnation_uid,
                    "retained_prefix_cursor": prefix.entries[-1].cursor,
                    "host_loss_cursor": reconciled.cursor,
                    "first_terminal_cursor": terminal_cursor,
                    "folded_through": summary.folded_through,
                    "feed_status": history_service_pb2.FeedStatus.Name(summary.feed_status),
                    "command_failed_count": 0,
                    "passed": True,
                },
                indent=2,
            )
            + "\n"
        )
