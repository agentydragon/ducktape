"""Dispatcher admission through a real k3s Sandbox executor to retained central-sampler History."""

import asyncio
import json
from uuid import uuid4

import grpc
import pytest

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.env.native.codex.testing import responses_sse
from agentplane.proto import event_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.central_sampler import central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_READY_SECONDS
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.native_environment import wait_until_running
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session import (
    create_exact_codex_session,
    submit_exact_input,
    wait_for_execution_progress,
    wait_for_history_fold,
    wait_for_setup,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import Text
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def pod_exec_session_rebinds_after_sandbox_suspend_resume(
    cluster: Cluster,
    environments: EnvironmentServiceClient,
    scripted: ScriptedUpstream,
    executor: Executor,
    model_id: str,
) -> None:
    """A resident central Session continues its next requested exec on the resumed Pod."""
    session_id = str(uuid4())
    first_command_id, resumed_command_id = str(uuid4()), str(uuid4())
    cwd = executor.cwd
    async with central_stack(cluster, template=executor.template) as deployed:
        target = identity_pb2.EnvironmentTarget(
            namespace=cluster.namespace, name=deployed.sandbox, uid=deployed.sandbox_uid
        )
        initial = await environments.get_environment(target)
        assert initial.configuration.attachments.workspace_volume_uid
        assert not initial.configuration.attachments.harness_store_uid
        assert not initial.configuration.harness_store_uid
        workspace = initial.observed_state.workspace_binding
        assert workspace.uid
        assert not await cluster.kubectl("get", "pvc", f"{target.name}-state", "--ignore-not-found", "-o", "name")
        pod = await cluster.get_object("pod", target.name)
        claims = [
            v["persistentVolumeClaim"]["claimName"] for v in pod["spec"]["volumes"] if "persistentVolumeClaim" in v
        ]
        assert claims == [workspace.name]

        with pytest.raises(grpc.aio.AioRpcError) as refused:
            await deployed.dispatcher.CreateSession(
                session_dispatcher_pb2.CreateSessionRequest(
                    session_id=str(uuid4()),
                    identity=deployed.identity,
                    spec=session_pb2.SessionSpec(
                        placement=session_pb2.SessionPlacement(
                            environment_hosted=session_pb2.EnvironmentHostedPlacement(
                                environment_uid=target.uid, harness=session_pb2.HARNESS_CODEX
                            )
                        ),
                        cwd=cwd,
                        model=model_id,
                    ),
                ),
                timeout=15,
            )
        assert refused.value.code() == grpc.StatusCode.FAILED_PRECONDITION
        assert "HarnessStore" in (refused.value.details() or "")
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)
        created = await create_exact_codex_session(deployed, session_id, model_id=model_id, cwd=cwd, setup_script=":\n")
        assert created.session.placement.central_sampler_v1.executor_environment_uid == deployed.sandbox_uid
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
                    model=model_id,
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
        async with asyncio.timeout(ENVIRONMENT_READY_SECONDS):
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
        await create_exact_codex_session(deployed, suspended_session_id, model_id=model_id, cwd=cwd, setup_script="")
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
        assert resumed.observed_state.workspace_binding == workspace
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
                    model=model_id,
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
