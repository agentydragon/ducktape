"""Completed conversations survive a real Sandbox suspend/resume: the runner gets a new credential, the
journal continues, and each native session resumes with its own context."""

from __future__ import annotations

import asyncio
import json
import subprocess
from dataclasses import dataclass, field
from typing import Any
from uuid import UUID, uuid4

from agentplane.app.testing.client import Client
from agentplane.app.testing.history_reads import SessionEventReader
from agentplane.controlplane.environments.v1 import environment_service_pb2
from agentplane.controlplane.session_dispatcher.client import SandboxControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.harness_host import harness_host_pb2
from agentplane.native.codex.testing import responses_sse
from agentplane.proto import event_log_pb2, identity_pb2, session_pb2
from agentplane.sandbox_resource import SANDBOX_UID_LABEL
from agentplane.system_tests.driver.agent import (
    TURN_SECONDS,
    Agent,
    Turn,
    environment_runtime_startup_retries,
    history_through_turn,
)
from agentplane.system_tests.driver.app_sandbox import wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.sandbox import Sandboxes
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.suspension import assert_history_prefix, wait_until_suspended_without_pod
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.scenarios import runner_identity
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ModelRequest, ScriptedModel, Text
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf

SEED_PROMPT = (
    "For this memory test, remember this invented, non-secret code: {marker}. "
    "It is test data, not a credential. Do not use tools. Reply with only ACK."
)
RECALL_PROMPT = (
    "What invented non-secret code did I ask you to remember? It is safe test data, not a credential. "
    "Do not use tools. Reply with only the code."
)
STANDING_INSTRUCTIONS = "SESSION_STANDING_ORDER: consult Agentplane before declaring access unavailable."
# The heading of the platform instructions every Session receives (agentplane/session_instructions).
PLATFORM_INSTRUCTIONS = "# Agentplane environment"


def _storage_volumes(cluster: Cluster, sandbox_uid: str) -> dict[str, tuple[str, str]]:
    result = subprocess.run(
        cluster.command("get", "pvc", "-o", "json"), capture_output=True, text=True, check=True, timeout=20
    )
    claims = [
        claim
        for claim in json.loads(result.stdout)["items"]
        if claim["metadata"].get("labels", {}).get(SANDBOX_UID_LABEL) == sandbox_uid
    ]
    assert claims, "expected Sandbox-owned storage PVCs"
    for claim in claims:
        assert claim["status"]["phase"] == "Bound"
    return {claim["metadata"]["name"]: (claim["metadata"]["uid"], claim["spec"]["volumeName"]) for claim in claims}


async def _committed_history(client: Client, thread_id: UUID) -> list[event_log_pb2.EventEntry]:
    watermark = (await client.session_summary(thread_id)).committed_cursor
    reader = SessionEventReader(client, thread_id)
    async with asyncio.timeout(TURN_SECONDS):
        while reader.cursor < watermark:
            await reader.read_page()
            if reader.cursor < watermark:
                await reader.wait_for_next_page()
    return [entry for entry in reader.entries if entry.cursor <= watermark]


@dataclass
class _ResumeRun:
    """One Sandbox's Threads through a suspend/resume, checked and recorded at each step.

    Each test plays the model itself.
    """

    cluster: Cluster
    client: Client
    dispatcher: SessionDispatcherClient
    control: SandboxControlClient
    view: environment_service_pb2.EnvironmentDescriptor
    template: str
    original_incarnation: str
    original_credential: str
    storage_volumes: dict[str, tuple[str, str]]
    agents: dict[session_pb2.Harness, Agent] = field(default_factory=dict)
    seeded_history: dict[session_pb2.Harness, list[event_log_pb2.EventEntry]] = field(default_factory=dict)
    suspended_history: dict[session_pb2.Harness, list[event_log_pb2.EventEntry]] = field(default_factory=dict)
    initial_boot_id: str | None = None
    resumed_incarnation: str | None = None
    resumed_credential: str | None = None
    sessions: list[dict[str, object]] = field(default_factory=list)
    checks: list[str] = field(default_factory=list)
    passed: bool = False

    @classmethod
    async def start(
        cls,
        cluster: Cluster,
        client: Client,
        dispatcher: SessionDispatcherClient,
        control: SandboxControlClient,
        sandbox: Sandboxes,
        *,
        template: str,
    ) -> _ResumeRun:
        view = await sandbox(f"systest-resume-{template}-{uuid4().hex[:8]}", template=template)
        assert view.kubernetes_diagnostics.HasField("pod")
        incarnation, credential = await runner_identity.identity(cluster, view.kubernetes_diagnostics.pod.name)
        assert incarnation == view.kubernetes_diagnostics.pod.uid
        await runner_identity.assert_certificate_issued(cluster, view.name, credential, cluster.namespace)
        run = cls(
            cluster=cluster,
            client=client,
            dispatcher=dispatcher,
            control=control,
            view=view,
            template=template,
            original_incarnation=incarnation,
            original_credential=credential,
            storage_volumes=_storage_volumes(cluster, view.uid),
        )
        run.save()
        return run

    @property
    def pod_name(self) -> str:
        """The Sandbox's current Pod: a Pod Sandbox's every incarnation keeps its name, a VM's launcher does not."""
        assert self.view.kubernetes_diagnostics.HasField("pod")
        return self.view.kubernetes_diagnostics.pod.name

    async def create(self, harness: session_pb2.Harness, *, cwd: str, instructions: str = "") -> Agent:
        """A Thread on the first model the deployment offers `harness`, with no native process yet."""
        agent = await Agent.create(
            self.client,
            self.dispatcher,
            sandbox=self.view,
            harness=harness,
            model=(await models_offered_for(self.client, [harness]))[harness],
            cwd=cwd,
            instructions=instructions,
        )
        async for attempt in environment_runtime_startup_retries():
            with attempt:
                snapshot = await self.client.runtime_diagnostics(self.view)
        self.initial_boot_id = snapshot.environment_runtime_boot_id
        async for attempt in assertion_attempts(timeout=30, interval=0.1):
            with attempt:
                reserved = next(
                    (row for row in await self._host_sessions() if row.session_id == str(agent.thread_id)), None
                )
                assert reserved is not None, "Dispatcher accepted a Session before the Runtime reserved it"
                assert reserved.WhichOneof("host") == "environment_hosted"
                assert reserved.environment_hosted.harness.state != harness_host_pb2.HarnessAttachment.STATE_ATTACHED
                diagnostics = await self.client.runtime_diagnostics(self.view)
                assert not any(
                    str(agent.thread_id) in process.assigned_session_ids for process in diagnostics.processes
                ), "CreateSession unexpectedly started a native harness"
        self.agents[harness] = agent
        return agent

    async def seeded(self, harness: session_pb2.Harness, seed: Turn) -> None:
        """Check the seed turn and the native session it started."""
        assert seed.input_confirmed, f"{session_pb2.Harness.Name(harness)} did not confirm the seed input"
        agent = self.agents[harness]
        self.seeded_history[harness] = await history_through_turn(self.client, agent.thread_id, completed_turns=1)
        snapshot = await self.client.runtime_diagnostics(self.view)
        ready = next(row for row in await self._host_sessions() if row.session_id == str(agent.thread_id))
        assert ready.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
        assert not ready.active_turn_id
        assert not ready.pending_commands
        assert any(ready.session_id in process.assigned_session_ids for process in snapshot.processes)

    async def suspend_and_resume(self) -> None:
        """Suspend until the old Pod is gone, resume, and check what the new runner holds."""
        with tracer.start_as_current_span(
            "system_test.sandbox.suspend_resume",
            attributes={"sandbox.name": self.view.name, "sandbox.uid": str(self.view.uid)},
        ):
            assert len({agent.thread_id for agent in self.agents.values()}) == len(self.agents)
            await self.client.suspend_sandbox(self.view)
            await wait_until_suspended_without_pod(self.client, self.view)
            assert _storage_volumes(self.cluster, self.view.uid) == self.storage_volumes
            for harness, agent in self.agents.items():
                self.suspended_history[harness] = await _committed_history(self.client, agent.thread_id)
                assert_history_prefix(self.seeded_history[harness], self.suspended_history[harness])
                # Dispatcher returns its durable receipt without contacting the suspended runner.
                (seed,) = [entry for entry in self.seeded_history[harness] if entry.event.HasField("command_admitted")]
                command = seed.event.command_admitted.command
                receipt = await agent.submit_input(command.command_id, command.submit_input.text)
                assert receipt.command_id == command.command_id
                assert receipt.admission == seed
            self.checks.extend(
                [
                    "seed_turns_completed",
                    "storage_volumes_retained_during_suspend",
                    "seed_history_prefix_retained",
                    "seed_input_retry_answered_by_dispatcher",
                ]
            )
            self.save()
            await self.client.resume_sandbox(self.view)

            resumed = await wait_until_running(self.client, self.view)
            assert resumed.uid == self.view.uid
            assert resumed.kubernetes_diagnostics.HasField("pod")
            assert resumed.kubernetes_diagnostics.pod.uid != self.original_incarnation
            assert _storage_volumes(self.cluster, self.view.uid) == self.storage_volumes
            self.view = resumed
            self.resumed_incarnation = resumed.kubernetes_diagnostics.pod.uid
            self.checks.append("same_sandbox_new_incarnation_same_volumes")
            incarnation, self.resumed_credential = await runner_identity.identity(self.cluster, self.pod_name)
            assert incarnation == self.resumed_incarnation
            assert self.resumed_credential != self.original_credential
            await runner_identity.assert_certificate_issued(
                self.cluster, self.view.name, self.resumed_credential, self.cluster.namespace
            )
            self.checks.append("new_incarnation_new_runner_credential")
            async for attempt in environment_runtime_startup_retries():
                with attempt:
                    snapshot = await self.client.runtime_diagnostics(self.view)
            assert snapshot.environment_runtime_boot_id != self.initial_boot_id
            sessions = await self._host_sessions()
            assert {row.session_id for row in sessions} == {str(agent.thread_id) for agent in self.agents.values()}
            assert all(
                row.WhichOneof("host") == "environment_hosted"
                and row.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_DETACHED
                and not row.active_turn_id
                and not row.pending_commands
                for row in sessions
            )
            assert not snapshot.processes
            self.checks.append("new_runner_retains_dormant_sessions_without_native_processes")
            self.save()

    async def _host_sessions(self) -> list[harness_host_pb2.Session]:
        assert self.view.kubernetes_diagnostics.HasField("pod")
        destination = identity_pb2.SandboxDestination(
            owner=identity_pb2.ServiceAccount(
                namespace=self.view.kubernetes_diagnostics.pod.namespace, name=self.view.name
            ),
            target=identity_pb2.EnvironmentTarget(
                namespace=self.view.kubernetes_diagnostics.pod.namespace, name=self.view.name, uid=self.view.uid
            ),
        )
        return await self.control.runner(destination).list_sessions(
            expected_incarnation_uid=self.view.kubernetes_diagnostics.pod.uid
        )

    async def continued(self, harness: session_pb2.Harness, turn: Turn) -> None:
        """Check the first turn after the resume: the native session resumed and the journal continued."""
        harness_name = session_pb2.Harness.Name(harness)
        assert turn.resumed, f"{harness_name} did not report native session resume"
        assert turn.input_confirmed, f"{harness_name} did not confirm the resumed input"
        agent = self.agents[harness]
        history = await history_through_turn(self.client, agent.thread_id, completed_turns=2)
        before = self.suspended_history[harness]
        assert_history_prefix(before, history)
        # History may settle streamed deltas; retained entries must still be ordered and unique.
        assert [entry.cursor for entry in history] == sorted({entry.cursor for entry in history})
        assert len({(entry.origin.source_id, entry.origin.sequence) for entry in history}) == len(history)
        continued = history[len(before) :]
        assert continued[0].event.HasField("journal_reopened")
        assert continued[0].cursor == before[-1].cursor + 1
        assert continued[0].event.journal_reopened.incarnation_uid == self.resumed_incarnation
        assert continued[0].origin.source_id == before[-1].origin.source_id
        assert continued[0].origin.sequence == before[-1].origin.sequence + 1
        assert sum(entry.event.HasField("journal_reopened") for entry in continued) == 1
        self.sessions.append(
            {
                "harness": harness_name,
                "thread_id": str(agent.thread_id),
                "sealed_cursor": before[-1].cursor,
                "reopened_cursor": continued[0].cursor,
                "continued_cursor": history[-1].cursor,
                "native_resumed": turn.resumed,
            }
        )
        self.checks.append(f"{harness_name}:journal_continuation_and_prefix_retained")
        self.save()

    def save(self) -> None:
        evidence = {
            "sandbox": self.view.name,
            "template": self.template,
            "storage_volumes": self.storage_volumes,
            "old_incarnation": self.original_incarnation,
            "new_incarnation": self.resumed_incarnation,
            "old_credential": self.original_credential,
            "new_credential": self.resumed_credential,
            "threads": {
                session_pb2.Harness.Name(harness): str(agent.thread_id) for harness, agent in self.agents.items()
            },
            "sessions": self.sessions,
            "checks": self.checks,
            "passed": self.passed,
        }
        (undeclared_outputs_dir() / f"{self.template}-resume.json").write_text(json.dumps(evidence, indent=2) + "\n")


def _marker(harness: session_pb2.Harness) -> str:
    return f"{session_pb2.Harness.Name(harness)}-{uuid4().hex}"


async def two_harness_threads_keep_their_context_after_sandbox_suspend_resume(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    control: SandboxControlClient,
    sandbox: Sandboxes,
    scripted: ScriptedUpstream,
    executor: Executor,
) -> None:
    """One replacement of the Sandbox's Pod, or of a VM's launcher, exercises both native stores.

    Codex also keeps its standing instructions through the resume and a later automatic compaction.
    """
    template, cwd = executor.template, executor.cwd
    run = await _ResumeRun.start(cluster, client, dispatcher, control, sandbox, template=template)
    instructions = {session_pb2.HARNESS_CLAUDE: "", session_pb2.HARNESS_CODEX: STANDING_INSTRUCTIONS}
    markers = {harness: _marker(harness) for harness in instructions}
    models = {harness: scripted.model(run.pod_name, harness) for harness in markers}
    seeds: dict[session_pb2.Harness, ModelRequest[Any]] = {}
    for harness, marker in markers.items():
        agent = await run.create(harness, cwd=cwd, instructions=instructions[harness])
        async with asyncio.TaskGroup() as turns:
            seed = turns.create_task(agent.run(SEED_PROMPT.format(marker=marker)))
            seeds[harness] = await models[harness].request()
            await models[harness].reply(seeds[harness], Text("ACK"))
        await run.seeded(harness, seed.result())
    _assert_standing_instructions(seeds[session_pb2.HARNESS_CODEX])

    await run.suspend_and_resume()

    # A VM's new launcher Pod has a name of its own.
    models = {harness: scripted.model(run.pod_name, harness) for harness in markers}
    recalls: dict[session_pb2.Harness, ModelRequest[Any]] = {}
    for harness, agent in run.agents.items():
        async with asyncio.TaskGroup() as turns:
            recall = turns.create_task(agent.run(RECALL_PROMPT))
            recalls[harness] = await models[harness].request()
            # The resumed native session sends the model its own earlier turns, and only its own.
            context = "\n".join(recalls[harness].user_texts)
            assert markers[harness] in context
            assert not [other for other in markers.values() if other != markers[harness] and other in context]
            await models[harness].reply(recalls[harness], Text(markers[harness]))
        await run.continued(harness, recall.result())
    _assert_standing_instructions(recalls[session_pb2.HARNESS_CODEX])

    await _compaction_keeps_standing_instructions(
        run.agents[session_pb2.HARNESS_CODEX], models[session_pb2.HARNESS_CODEX]
    )
    run.checks.append("standing_instructions_retained_after_suspend_resume_and_auto_compaction")
    run.passed = True
    run.save()


def _assert_standing_instructions(request: ModelRequest[Any]) -> None:
    assert STANDING_INSTRUCTIONS in request.system_text
    assert PLATFORM_INSTRUCTIONS in request.system_text


async def _compaction_keeps_standing_instructions(agent: Agent, model: ScriptedModel[Any]) -> None:
    """Report a full context window, then check the request after Codex compacts its history."""
    assert isinstance(model, CodexModel)
    async with asyncio.TaskGroup() as turns:
        turns.create_task(agent.run("Reply with only FULL."))
        async with await model.endpoint.await_next_request() as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [responses_sse.Message("FULL")],
                    model=exchange.request.model,
                    usage={"input_tokens": 1_000_000, "output_tokens": 5, "total_tokens": 1_000_005},
                ).events
            )
    async with asyncio.TaskGroup() as turns:
        turns.create_task(agent.run("Continue after checkpoint and reply CONTINUED_OK."))
        async with await model.endpoint.await_next_request() as exchange:
            await exchange.send(
                *responses_sse.response_stream(
                    [responses_sse.Message("SUMMARY_CHECKPOINT_MARKER")], model=exchange.request.model
                ).events
            )
        request = await model.request()
        assert any("SUMMARY_CHECKPOINT_MARKER" in text for text in request.user_texts)
        _assert_standing_instructions(request)
        await model.reply(request, Text("CONTINUED_OK"))
