"""Pod scenario bindings with fresh Sessions and explicit runner ownership."""

from collections.abc import Awaitable, Callable

import pytest

# gazelle:include_dep @pypi//protobuf
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.environment import POD
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.harness_pair import run_harness_pair
from agentplane.system_tests.driver.native_platform import environment_harness_host
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.scenarios import (
    codex_websockets,
    dispatcher_roll,
    egress,
    idle_resume,
    launch_presets,
    session_delegation,
    suspend_resume,
)
from agentplane.system_tests.suites.pod_worker import Worker

type Scenario = Callable[[Worker], Awaitable[None]]


async def a_live_session_continues_through_a_dispatcher_roll(worker: Worker) -> None:
    async with worker.fresh_environments() as case:
        harness = session_pb2.HARNESS_CODEX
        models = await models_offered_for(case.client, [harness])
        await dispatcher_roll.a_live_session_continues_through_a_dispatcher_roll(
            worker.cluster, case.client, worker.dispatcher, case.environments, harness, models[harness], worker.scripted
        )


async def the_model_call_goes_through_the_proxy_and_a_live_policy_grant_takes_effect(worker: Worker) -> None:
    async with worker.reused_environment() as case:
        await run_harness_pair(
            case.client,
            lambda harness, model: egress.the_model_call_itself_goes_through_the_proxy(
                worker.cluster, case.client, worker.dispatcher, case.environment, harness, model, worker.scripted
            ),
        )
        await egress.its_identity_reads_its_own_egress_rules_and_decisions_through_actions(
            worker.cluster, case.environment
        )
        # Last on this Environment: the grant changes what it may reach until the binding is deleted.
        harness = session_pb2.HARNESS_CLAUDE
        models = await models_offered_for(case.client, [harness])
        await egress.a_policy_granted_after_the_environment_is_running_takes_effect(
            worker.cluster, case.client, worker.dispatcher, case.environment, harness, models[harness], worker.scripted
        )


async def an_identity_drives_a_session_it_was_granted(worker: Worker) -> None:
    # The worker's harness does not matter to the Session Actions; the harness suites cover both.
    harness = session_pb2.HARNESS_CODEX
    async with worker.fresh_environments() as case, PolicyObjects(worker.cluster) as policies:
        models = await models_offered_for(case.client, [harness])
        await session_delegation.an_identity_drives_a_session_it_was_granted(
            worker.cluster,
            case.client,
            worker.dispatcher,
            case.environments,
            harness,
            models[harness],
            worker.scripted,
            policies,
            "systest-delegation",
        )


async def a_preset_launches_an_initialized_editable_codex_session(worker: Worker) -> None:
    async with worker.fresh_environments() as case:
        await launch_presets.a_preset_launches_an_initialized_editable_codex_session(
            case.client, worker.dispatcher, case.environments, worker.scripted
        )


async def two_harness_sessions_keep_their_context_after_environment_suspend_resume(worker: Worker) -> None:
    async with worker.fresh_environments() as case, environment_harness_host(worker.cluster) as control:
        await suspend_resume.two_harness_sessions_keep_their_context_after_environment_suspend_resume(
            worker.cluster,
            case.client,
            worker.dispatcher,
            control,
            case.environments,
            worker.scripted,
            Executor(backend=POD, cwd="/state/workspaces/work"),
        )


async def operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control(worker: Worker) -> None:
    async with worker.fresh_environments() as case:
        await idle_resume.operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control(
            worker.cluster, case.client, worker.dispatcher, case.environments, worker.scripted
        )


async def codex_continues_both_turns_on_one_attributed_socket(worker: Worker) -> None:
    async with worker.fresh_environments() as case:
        await codex_websockets.codex_continues_both_turns_on_one_attributed_socket(
            worker.cluster, case.client, worker.dispatcher, case.environments, worker.scripted
        )


SCENARIOS = (
    # Exclusive: the roll replaces the Dispatcher Pod that every other case's Sessions use.
    pytest.param(
        a_live_session_continues_through_a_dispatcher_roll,
        marks=[pytest.mark.scripted_model, pytest.mark.exclusive_case],
    ),
    # Exclusive: every Pod that starts meanwhile gets this case's Codex configuration.
    pytest.param(
        codex_continues_both_turns_on_one_attributed_socket,
        marks=[pytest.mark.scripted_model, pytest.mark.exclusive_case],
    ),
    pytest.param(
        the_model_call_goes_through_the_proxy_and_a_live_policy_grant_takes_effect, marks=pytest.mark.scripted_model
    ),
    pytest.param(
        operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control, marks=pytest.mark.scripted_model
    ),
    pytest.param(a_preset_launches_an_initialized_editable_codex_session, marks=pytest.mark.scripted_model),
    pytest.param(an_identity_drives_a_session_it_was_granted, marks=pytest.mark.scripted_model),
    pytest.param(
        two_harness_sessions_keep_their_context_after_environment_suspend_resume, marks=pytest.mark.scripted_model
    ),
)
