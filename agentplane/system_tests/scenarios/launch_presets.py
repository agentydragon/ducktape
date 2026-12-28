"""A launch preset, from the preset list to a resumed Sandbox. The k3s target configures the preset
(`launch_preset.py`)."""

from __future__ import annotations

import asyncio
from uuid import uuid4

from tenacity import AsyncRetrying

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import environment_lifecycle_pb2, session_pb2
from agentplane.system_tests.deployment import launch_preset
from agentplane.system_tests.driver.agent import RUNNER_ANSWERS_SECONDS, Agent
from agentplane.system_tests.driver.app_environment import wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_READY_SECONDS, Environments
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.tracing import tracer
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ShellCall, Text

INSTRUCTIONS = "Test instructions that override the preset's for this session."


def _polling(seconds: float) -> AsyncRetrying:
    return assertion_attempts(timeout=seconds, interval=0.2, reraise=True)


async def a_preset_launches_an_initialized_editable_codex_session(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    environments: Environments,
    scripted: ScriptedUpstream,
) -> None:
    with tracer.start_as_current_span(
        "system_test.launch_preset.resolve", record_exception=False, set_status_on_exception=False
    ):
        presets = await client.presets()
        preset = {preset.name: preset for preset in presets.presets}[launch_preset.ENVIRONMENT_PRESET]
        session_preset = presets.session_presets[preset.session_preset]
    assert session_preset.harness == session_pb2.HARNESS_CODEX

    # As the launch form does: allocate the Volumes, then launch on the preset's backend.
    async with native_environment_client(cluster) as native:
        spec = await native.create_spec(
            environment_service_pb2.EnvironmentSpec(kubernetes_pod=preset.kubernetes_pod),
            workspace_storage_class="local-path",
            workspace_bytes=1 << 30,
        )
    view = await environments(
        "systest-test-preset", spec=spec, preset=launch_preset.ENVIRONMENT_PRESET, policies=list(preset.policy_sets)
    )
    assert view.configuration.preset == launch_preset.ENVIRONMENT_PRESET

    with tracer.start_as_current_span(
        "system_test.launch_preset.admit_first_session", record_exception=False, set_status_on_exception=False
    ):
        first_id = uuid4()
        session = await client.create_session(
            first_id, environment_uid=view.uid, identity_uid=view.identity_uid, overrides={"instructions": INSTRUCTIONS}
        )
        assert session.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_WAITING
        await client.wait_for_session_acceptance(
            dispatcher, first_id, session=session, timeout_s=RUNNER_ANSWERS_SECONDS
        )
        first = await client.wait_for_session_feed(first_id, timeout_s=RUNNER_ANSWERS_SECONDS)
    expected_reasoning_effort = session_preset.reasoning_effort if session_preset.HasField("reasoning_effort") else None
    assert (first.harness, first.model, first.reasoning_effort) == (
        session_pb2.HARNESS_CODEX,
        session_preset.model,
        expected_reasoning_effort,
    )

    assert view.kubernetes_diagnostics.HasField("pod")
    model = scripted.model(view.uid, session_pb2.HARNESS_CODEX)
    agent = Agent(client, dispatcher, session_id=first.id, cursor=first.last_cursor)
    with tracer.start_as_current_span(
        "system_test.launch_preset.initialized_turn", record_exception=False, set_status_on_exception=False
    ):
        async with asyncio.TaskGroup() as turns:
            turn = turns.create_task(agent.run("Report what the workspace's ready marker says."))
            request = await model.request()
            # The preset's model and the session's own instructions reach the model.
            assert request.model == session_preset.model
            assert INSTRUCTIONS in request.system_text, request.system_text
            await model.reply(
                request, ShellCall(call_id="read-ready-marker", command=f"cat {launch_preset.READY_MARKER}")
            )
            request = await model.request()
            # The Session preset's setup script ran before the first command.
            assert any(output.contains(launch_preset.READY_TEXT) for output in request.tool_outputs), (
                request.tool_outputs
            )
            await model.reply(request, Text("The workspace is initialized."))
        assert launch_preset.READY_TEXT in turn.result().transcript

    previous_incarnation = view.kubernetes_diagnostics.pod.uid
    with tracer.start_as_current_span(
        "system_test.launch_preset.suspend_queue", record_exception=False, set_status_on_exception=False
    ):
        await client.suspend_environment(view)
        async for attempt in _polling(ENVIRONMENT_READY_SECONDS):
            with attempt:
                suspended = await client.get_environment(view)
                assert suspended.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
                assert not suspended.kubernetes_diagnostics.HasField("pod"), f"Sandbox {view.name} still has a Pod"

        suspended_id = uuid4()
        suspended_session = await client.create_session(
            suspended_id, environment_uid=view.uid, identity_uid=view.identity_uid
        )
        assert suspended_session.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_WAITING
        assert not suspended_session.status.HasField("delivery_blocker")
        assert suspended_session.status.wake_assessment.state == environment_lifecycle_pb2.WAKE_STATE_NOT_EVALUATED
        async for attempt in _polling(RUNNER_ANSWERS_SECONDS):
            with attempt:
                suspended_session = await dispatcher.get_session(str(suspended_id))
                if (
                    suspended_session.status.materialization
                    != session_dispatcher_pb2.SessionStatus.MATERIALIZATION_WAITING
                ):
                    raise RuntimeError(f"Suspended Session {suspended_id} left WAITING: {suspended_session.status}")
                status = suspended_session.status
                assert status.HasField("delivery_blocker"), f"Suspended Session {suspended_id}: {status}"
                assert (
                    status.delivery_blocker.kind
                    == environment_lifecycle_pb2.DELIVERY_BLOCKER_KIND_OPERATOR_REQUESTED_STOP
                )
                assert status.wake_assessment.state == environment_lifecycle_pb2.WAKE_STATE_DENIED
                assert status.wake_assessment.reason == environment_lifecycle_pb2.WAKE_REASON_OPERATOR_REQUESTED_STOP
        still_suspended = await client.get_environment(view)
        assert still_suspended.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
        assert not still_suspended.kubernetes_diagnostics.HasField("pod")

    with tracer.start_as_current_span(
        "system_test.launch_preset.resume_and_accept", record_exception=False, set_status_on_exception=False
    ):
        await client.resume_environment(view)
        resumed = await wait_until_running(client, view)
        assert resumed.uid == view.uid
        assert resumed.kubernetes_diagnostics.HasField("pod")
        assert resumed.kubernetes_diagnostics.pod.uid != previous_incarnation
        await client.wait_for_session_acceptance(
            dispatcher, suspended_id, session=suspended_session, timeout_s=RUNNER_ANSWERS_SECONDS
        )
        await client.wait_for_session_view(suspended_id, timeout_s=RUNNER_ANSWERS_SECONDS)


# `session_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf
