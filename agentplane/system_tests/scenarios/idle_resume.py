"""Identity and operator authority over an idle Pod."""

from __future__ import annotations

import asyncio
import json
import shlex
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Any
from uuid import uuid4

from google.protobuf.json_format import MessageToDict

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import event_pb2, session_pb2
from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.agent import WORKING_DIRECTORY, Agent, history_through_turn
from agentplane.system_tests.driver.app_environment import wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import POD_TEMPLATE, Environments
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.suspension import (
    POD_TRANSITION_SECONDS,
    assert_history_prefix,
    wait_until_suspended_without_pod,
)
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf


@asynccontextmanager
async def _resume_grant(cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor) -> AsyncIterator[None]:
    name = f"{view.name}-resume"
    rules: list[dict[str, Any]] = [
        {
            "type": "environment",
            "operations": ["resume"],
            "environments": [{"sandbox": {"uid": view.uid}, "boundIdentity": {"self": True}}],
        }
    ]
    async with PolicyObjects(cluster=cluster) as policies:
        await policies.create_set(name, rules)
        binding = await policies.create_identity_binding(name, identity_name=view.identity_name, policy_sets=[name])
        await policies.wait_ready(binding, "EnvironmentReady")
        yield


async def operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Environments,
    scripted: ScriptedUpstream,
) -> None:
    """An explicit grant controls Identity resume; an operator later resumes without replaying work."""
    view = await sandbox(
        f"systest-explicit-resume-{uuid4().hex[:8]}", template=POD_TEMPLATE, idle_suspend_after_seconds=20
    )
    assert view.kubernetes_diagnostics.HasField("pod")
    assert view.identity_name
    assert not view.HasField("execution_account")
    old_pod = view.kubernetes_diagnostics.pod

    harness = session_pb2.HARNESS_CODEX
    model_name = (await models_offered_for(client, [harness]))[harness]
    agent = await Agent.create(
        client, dispatcher, sandbox=view, harness=harness, model=model_name, cwd=WORKING_DIRECTORY
    )
    model = scripted.model(old_pod.name, harness)
    # A token is a generation precondition, not authority. Even the operator's current token
    # cannot give this authenticated Identity permission to control the Environment lifecycle.
    assert view.actions.resume_token
    resume_command = shlex.join(
        [CLI, "--json", "environments", "resume", view.name, view.uid, "--resume-token", view.actions.resume_token]
    )
    denied_turn = await model.run_shell(agent.run, resume_command + " || true")
    denied = denied_turn.shell_json(resume_command + " || true")
    assert denied["error"]["code"] == "PERMISSION_DENIED", denied_turn.transcript
    async with _resume_grant(cluster, view):
        granted_turn = await model.run_shell(agent.run, resume_command)
        granted = granted_turn.shell_json(resume_command)
        assert granted["outcome"] == "RESUME_OUTCOME_ALREADY_RUNNING", granted_turn.transcript
        assert granted["eligibility"]["reason"] == "RESUME_ELIGIBILITY_REASON_ALLOWED_IDENTITY_GRANT", granted
    failed_prompt = "Reply with exactly MODEL_HTTP_ERROR."
    failed_task = asyncio.create_task(agent.run(failed_prompt))
    for _ in range(3):
        request = await model.request()
        assert request.user_texts[-1] == failed_prompt
        await model.http_error(request)
    try:
        await failed_task
    except AssertionError as error:
        if "TURN_STATUS_FAILED" not in str(error):
            raise AssertionError(f"unexpected failure for the original command: {error}") from error
    else:
        raise AssertionError("the scripted upstream errors did not fail the original command")

    failed_history = await history_through_turn(client, agent.thread_id, completed_turns=3)
    failed_entry = [entry for entry in failed_history if entry.event.HasField("command_admitted")][-1]
    failed_command_id = failed_entry.event.command_admitted.command.command_id
    (failed_turn_entry,) = [
        entry
        for entry in failed_history
        if entry.event.HasField("turn_completed") and entry.event.turn_completed.status == event_pb2.TURN_STATUS_FAILED
    ]

    async with asyncio.timeout(POD_TRANSITION_SECONDS + 120):
        suspended = await wait_until_suspended_without_pod(client, view, idle=True)
    assert suspended.uid == view.uid

    resume = await client.resume_sandbox(view)
    assert resume.outcome == environment_service_pb2.RESUME_OUTCOME_REQUESTED, resume
    assert resume.HasField("wake_generation"), resume
    assert resume.wake_generation == suspended.actions.wake_generation + 1, (suspended, resume)

    resumed = await wait_until_running(client, view)
    assert resumed.kubernetes_diagnostics.HasField("pod")
    assert resumed.kubernetes_diagnostics.pod.uid != old_pod.uid
    assert resumed.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING

    resumed_model = scripted.model(resumed.kubernetes_diagnostics.pod.name, harness)
    fresh_turn = await resumed_model.run_shell(agent.run, "printf 'EXPLICIT_RESUME_EXEC_OK\\n'")
    assert fresh_turn.input_confirmed
    assert fresh_turn.resumed
    assert any("EXPLICIT_RESUME_EXEC_OK" in output for output in fresh_turn.tool_outputs), fresh_turn.transcript

    resumed_history = await history_through_turn(client, agent.thread_id, completed_turns=4)
    assert_history_prefix(failed_history, resumed_history)
    admitted = [
        entry.event.command_admitted.command.command_id
        for entry in resumed_history
        if entry.event.HasField("command_admitted")
    ]
    assert len(admitted) == 4, (
        f"expected denied and granted lifecycle probes, failed command and fresh command, got {admitted}"
    )
    assert admitted[2] == failed_command_id
    fresh_turn_command_id = admitted[3]
    assert fresh_turn_command_id != failed_command_id
    (retained_failed_turn,) = [
        entry
        for entry in resumed_history
        if entry.event.HasField("turn_completed") and entry.event.turn_completed.status == event_pb2.TURN_STATUS_FAILED
    ]
    assert retained_failed_turn.SerializeToString() == failed_turn_entry.SerializeToString()

    (undeclared_outputs_dir() / "explicit-resume-idle-pod.json").write_text(
        json.dumps(
            {
                "sandbox": MessageToDict(view, preserving_proto_field_name=True),
                "identity_name": view.identity_name,
                "identity_resume_denial": denied["error"],
                "explicit_identity_grant": granted,
                "old_pod_uid": old_pod.uid,
                "new_pod_uid": resumed.kubernetes_diagnostics.pod.uid,
                "resumed_by": "operator",
                "failed_command_id": failed_command_id,
                "failed_turn_id": failed_turn_entry.event.turn_completed.turn_id,
                "fresh_command_id": fresh_turn_command_id,
                "fresh_exec_output": [
                    output for output in fresh_turn.tool_outputs if "EXPLICIT_RESUME_EXEC_OK" in output
                ],
            },
            indent=2,
        )
        + "\n"
    )
