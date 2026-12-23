"""Pod scenario bindings with fresh Sessions and explicit runner ownership."""

import asyncio
from collections.abc import Awaitable, Callable

import httpx
import pytest

# gazelle:include_dep @pypi//protobuf
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.harness_pair import run_harness_pair, run_harness_pair_in_own_sandboxes
from agentplane.system_tests.driver.native_platform import sandbox_harness_host
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE
from agentplane.system_tests.scenarios import (
    agent_messaging,
    dispatcher_roll,
    egress,
    idle_resume,
    launch_presets,
    orchestration,
    runner_credentials,
    suspend_resume,
)
from agentplane.system_tests.suites.pod_worker import Worker

type Scenario = Callable[[Worker], Awaitable[None]]


async def an_agent_messages_another_which_reads_and_acknowledges_it(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        await agent_messaging.an_agent_messages_another_which_reads_and_acknowledges_it(
            worker.cluster, case.client, worker.dispatcher, case.sandboxes, worker.scripted
        )


async def a_policy_granted_after_the_sandbox_is_running_takes_effect(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        harness = session_pb2.HARNESS_CLAUDE
        models = await models_offered_for(case.client, [harness])
        await egress.a_policy_granted_after_the_sandbox_is_running_takes_effect(
            worker.cluster, case.client, worker.dispatcher, case.sandboxes, harness, models[harness], worker.scripted
        )


async def a_live_session_continues_through_a_dispatcher_roll(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        harness = session_pb2.HARNESS_CODEX
        models = await models_offered_for(case.client, [harness])
        await dispatcher_roll.a_live_session_continues_through_a_dispatcher_roll(
            worker.cluster,
            worker.base_url,
            worker.token,
            case.client,
            worker.dispatcher,
            case.sandboxes,
            harness,
            models[harness],
            worker.scripted,
        )


async def the_model_call_itself_goes_through_the_proxy(worker: Worker) -> None:
    async with worker.reused_sandbox() as case:
        await run_harness_pair(
            case.client,
            lambda harness, model: egress.the_model_call_itself_goes_through_the_proxy(
                worker.cluster, case.client, worker.dispatcher, case.sandbox, harness, model, worker.scripted
            ),
        )


async def a_launcher_drives_only_the_sandbox_it_launched(worker: Worker) -> None:
    # The launched Sandbox's harness does not matter to the orchestration Actions; the harness suites cover both.
    harness = session_pb2.HARNESS_CODEX
    async with (
        worker.fresh_sandboxes() as case,
        httpx.AsyncClient(
            base_url=worker.base_url, headers={"Authorization": f"Bearer {worker.token}"}, timeout=30
        ) as operator,
        PolicyObjects(worker.cluster) as policies,
    ):
        models = await models_offered_for(case.client, [harness])
        await orchestration.launcher_drives_only_the_sandbox_it_launched(
            worker.cluster,
            operator,
            case.client,
            worker.dispatcher,
            case.sandboxes,
            harness,
            models[harness],
            worker.scripted,
            policies,
            "systest-launcher",
        )


async def a_preset_launches_an_initialized_editable_codex_thread(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        await launch_presets.a_preset_launches_an_initialized_editable_codex_thread(
            case.client, worker.dispatcher, case.sandboxes, worker.scripted
        )


async def pod_mtls_session_survives_replacement_and_keeps_history(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        async with asyncio.timeout(600):
            await run_harness_pair_in_own_sandboxes(
                worker.cluster,
                case.client,
                lambda harness, model, sandboxes: (
                    runner_credentials.pod_mtls_session_survives_replacement_and_keeps_history(
                        worker.cluster, case.client, worker.dispatcher, sandboxes, harness, model, worker.scripted
                    )
                ),
            )


async def codex_standing_instructions_after_suspend_and_compact(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case, sandbox_harness_host(worker.cluster) as control:
        await suspend_resume.codex_standing_instructions_after_suspend_and_compact(
            worker.cluster, case.client, worker.dispatcher, control, case.sandboxes, worker.scripted
        )


async def two_harness_threads_keep_their_context_after_sandbox_suspend_resume(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case, sandbox_harness_host(worker.cluster) as control:
        await suspend_resume.two_harness_threads_keep_their_context_after_sandbox_suspend_resume(
            worker.cluster,
            case.client,
            worker.dispatcher,
            control,
            case.sandboxes,
            worker.scripted,
            Executor(template=POD_TEMPLATE, cwd="/state/workspaces/work"),
        )


async def operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control(worker: Worker) -> None:
    async with worker.fresh_sandboxes() as case:
        await idle_resume.operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control(
            worker.cluster, case.client, worker.dispatcher, case.sandboxes, worker.scripted
        )


SCENARIOS = (
    # Exclusive: the roll replaces the Dispatcher Pod that every other case's Sessions use.
    pytest.param(
        a_live_session_continues_through_a_dispatcher_roll,
        marks=[pytest.mark.scripted_model, pytest.mark.exclusive_case, pytest.mark.case_timeout(600)],
    ),
    pytest.param(the_model_call_itself_goes_through_the_proxy, marks=pytest.mark.scripted_model),
    pytest.param(
        operator_resumes_an_idle_pod_without_granting_its_identity_lifecycle_control,
        marks=[pytest.mark.scripted_model, pytest.mark.case_timeout(600)],
    ),
    pytest.param(an_agent_messages_another_which_reads_and_acknowledges_it, marks=pytest.mark.scripted_model),
    pytest.param(a_policy_granted_after_the_sandbox_is_running_takes_effect, marks=pytest.mark.scripted_model),
    pytest.param(a_preset_launches_an_initialized_editable_codex_thread, marks=pytest.mark.scripted_model),
    pytest.param(a_launcher_drives_only_the_sandbox_it_launched, marks=pytest.mark.scripted_model),
    pytest.param(
        pod_mtls_session_survives_replacement_and_keeps_history,
        marks=[pytest.mark.scripted_model, pytest.mark.case_timeout(600)],
    ),
    pytest.param(codex_standing_instructions_after_suspend_and_compact, marks=pytest.mark.scripted_model),
    pytest.param(two_harness_threads_keep_their_context_after_sandbox_suspend_resume, marks=pytest.mark.scripted_model),
)
