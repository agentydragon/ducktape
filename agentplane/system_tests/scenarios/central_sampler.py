"""Environment-free Sampler Sessions using a real k3s Environment through explicit process tools."""

import asyncio
import json
from uuid import uuid4

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.env.native.codex.testing import responses_sse
from agentplane.proto import event_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.central_sampler import central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_READY_SECONDS, POD
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient
from agentplane.system_tests.driver.native_environment import wait_until_running
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.session import (
    create_sampler_session,
    submit_exact_input,
    wait_for_history_fold,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import Text
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


async def pod_exec_session_rebinds_after_environment_suspend_resume(
    cluster: Cluster, environments: EnvironmentServiceClient, scripted: ScriptedUpstream, model_id: str
) -> None:
    """A resident central Session continues its next requested exec on the resumed Pod."""
    session_id = str(uuid4())
    first_command_id, resumed_command_id = str(uuid4()), str(uuid4())
    async with central_stack(cluster, backend=POD, retain_identity_for_sessions=True) as deployed:
        target = identity_pb2.EnvironmentTarget(
            namespace=cluster.namespace, name=deployed.environment_name, uid=deployed.environment_uid
        )
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)
        created = await create_sampler_session(deployed, session_id, model_id=model_id)
        assert not created.session.placement.central_sampler_v1.HasField("executor_environment_uid")
        submitted = await submit_exact_input(
            deployed,
            session_id,
            command_id=first_command_id,
            text="Start a process that records one marker and remains running.",
        )
        assert submitted.dispatch.command_id == first_command_id

        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        assert request.native.code_mode
        first_cell = (
            _process_tools(deployed.environment_uid)
            + """
const started = await processRPC("StartProcess", {
  argv: ["/bin/sh", "-ec", "echo before-resume >> incarnation.txt; echo ready; read -r unused"],
  cwd: "file:///state/workspaces", pipe_stdin: true, idle_timeout: "60s",
});
let page = started.output;
let stdout = page.stdout ?? "";
while (!page.closed && !stdout.includes("ready")) {
  ({output: page} = await processRPC("ReadProcess", {
    process_id: started.process_id, offset: page.next_offset ?? "0", wait: "1s"
  }));
  stdout += page.stdout ?? "";
}
if (page.closed) throw new Error("expected a live process");
text(JSON.stringify({process_id: started.process_id, stdout}));
"""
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
        (output,) = [output for output in request.tool_outputs if output.call_id == "start-pre-resume-process"]
        started = _cell_output(output.blocks)
        assert started["process_id"]
        assert started["stdout"].splitlines() == ["ready"]
        await model.reply(request, Text("The pre-resume process is running."))
        await wait_for_turn_status(deployed, session_id, first_command_id, event_pb2.TURN_STATUS_COMPLETED)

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
        await create_sampler_session(deployed, suspended_session_id, model_id=model_id)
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
        assert resumed.uid == deployed.environment_uid
        assert resumed.kubernetes_diagnostics.HasField("pod")
        assert resumed.kubernetes_diagnostics.pod.uid != previous_incarnation
        # Wait for the process route to reach the replacement Pod.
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
            _process_tools(deployed.environment_uid)
            + """
await runToExit("echo after-resume >> incarnation.txt; cat incarnation.txt", "file:///state/workspaces");
"""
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
        result = _cell_output(exec_output.blocks)
        assert result["exit_code"] == 0, result
        assert result["stdout"].splitlines() == ["before-resume", "after-resume"]

        summary = await wait_for_history_fold(deployed, session_id, terminal)
        assert not summary.HasField("environment_uid")
        assert summary.executor_environment_uids == [deployed.environment_uid]
        assert not host_status.central_sampler_v1.HasField("blocked"), host_status
        (undeclared_outputs_dir() / "central-sampler-pod-resume.json").write_text(
            json.dumps(
                {
                    "session_id": session_id,
                    "environment": deployed.environment_name,
                    "environment_uid": deployed.environment_uid,
                    "previous_incarnation_uid": previous_incarnation,
                    "resumed_incarnation_uid": resumed.kubernetes_diagnostics.pod.uid,
                    "first_command_id": first_command_id,
                    "resumed_command_id": resumed_command_id,
                    "workspace_output": result["stdout"],
                    "passed": True,
                },
                indent=2,
            )
            + "\n"
        )


async def session_without_environment_uses_process_tools(
    cluster: Cluster, scripted: ScriptedUpstream, model_id: str
) -> None:
    session_id, first_id, process_id = (str(uuid4()) for _ in range(3))
    async with central_stack(cluster, backend=POD, retain_identity_for_sessions=True) as deployed:
        created = await create_sampler_session(deployed, session_id, model_id=model_id)
        assert not created.session.placement.central_sampler_v1.HasField("executor_environment_uid")
        model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(model, CodexModel)

        await submit_exact_input(deployed, session_id, command_id=first_id, text="Reply before using any Executor.")
        await model.reply(await model.request(), Text("Ready."))
        first_cursor = await wait_for_turn_status(deployed, session_id, first_id, event_pb2.TURN_STATUS_COMPLETED)
        first_summary = await wait_for_history_fold(deployed, session_id, first_cursor)
        assert first_summary.attached.setup_state == session_pb2.SETUP_STATE_NOT_REQUIRED
        assert not first_summary.HasField("environment_uid")

        deployment = "deployment/central-sampler"
        await cluster.kubectl("rollout", "restart", deployment)
        await cluster.wait_for_rollout(deployment)

        await submit_exact_input(deployed, session_id, command_id=process_id, text="Run the test command.")
        request = await model.request()
        assert request.native.client_metadata.session_id == session_id
        cell = (
            _process_tools(deployed.environment_uid)
            + """
if (Object.hasOwn(tools, "exec_command") || Object.hasOwn(tools, "write_stdin")) {
  throw new Error("A Session without an Environment must not have fixed command tools");
}
await runToExit("printf test-process-output", "file:///tmp");
"""
        )
        async with request._exchange as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [responses_sse.CustomToolCall("test-process-call", "exec", cell)], model=model_id
                ).events
            )
        followup = await model.request()
        (output,) = [item for item in followup.tool_outputs if item.call_id == "test-process-call"]
        assert _cell_output(output.blocks) == {"stdout": "test-process-output", "exit_code": 0}
        await model.reply(followup, Text("The command completed."))
        last_cursor = await wait_for_turn_status(deployed, session_id, process_id, event_pb2.TURN_STATUS_COMPLETED)
        summary = await wait_for_history_fold(deployed, session_id, last_cursor)
        assert not summary.HasField("environment_uid")
        assert summary.executor_environment_uids == [deployed.environment_uid]
        assert summary.attached.session_id == session_id
        assert last_cursor > first_cursor


# gazelle:include_dep @pypi//protobuf


def _cell_output(blocks: list[str]) -> dict:
    raw = "\n".join(blocks)
    assert raw.startswith("Script completed\n"), raw
    _, separator, result_json = raw.partition("Output:\n")
    assert separator, raw
    result: object = json.loads(result_json)
    assert isinstance(result, dict), result
    return result


def _process_tools(environment_uid: str) -> str:
    return (
        "const environment_uid = "
        + json.dumps(environment_uid)
        + ";\n"
        + """
async function processRPC(name, args) {
  const reply = await tools["processes__" + name]({arguments: {environment_uid, ...args}});
  if (reply.isError || reply.structuredContent.rpc_error) throw new Error(JSON.stringify(reply));
  return reply.structuredContent;
}
async function runToExit(command, cwd) {
  const started = await processRPC("StartProcess", {
    argv: ["/bin/sh", "-ec", command], cwd, idle_timeout: "60s"
  });
  let page = started.output;
  let stdout = page.stdout ?? "";
  while (!page.closed || page.more) {
    ({output: page} = await processRPC("ReadProcess", {
      process_id: started.process_id, offset: page.next_offset ?? "0", wait: "1s"
    }));
    stdout += page.stdout ?? "";
  }
  await processRPC("ReleaseProcess", {process_id: started.process_id});
  text(JSON.stringify({stdout, exit_code: page.exit_code}));
}
"""
    )
