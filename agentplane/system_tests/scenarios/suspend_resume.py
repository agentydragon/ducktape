"""Completed conversations survive a real Environment suspend/resume: the runner gets a new credential, the
journal continues, and each native session resumes with its own context."""

from __future__ import annotations

import asyncio
import json
from dataclasses import dataclass, field
from typing import Any
from uuid import UUID, uuid4

from agentplane.app.testing.client import Client
from agentplane.app.testing.history_reads import SessionEventReader
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.harness_host import harness_host_pb2
from agentplane.proto import event_log_pb2, identity_pb2, session_pb2
from agentplane.system_tests.driver.agent import (
    TURN_SECONDS,
    Agent,
    Turn,
    environment_runtime_startup_retries,
    history_through_turn,
)
from agentplane.system_tests.driver.app_environment import wait_until_running
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Backend, Environments
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.suspension import assert_history_prefix, wait_until_suspended_without_pod
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.scenarios import runner_identity
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ModelRequest, Text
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


async def _storage_volumes(cluster: Cluster, target: EnvironmentRef) -> dict[str, tuple[str, str]]:
    async with native_environment_client(cluster) as environment:
        volumes = await environment.attached_volumes(target)
    claims = {}
    for volume in (volumes.harness_store, volumes.workspace):
        claim = await cluster.get_object("pvc", volume.kubernetes.claim_name)
        assert claim["metadata"]["uid"] == volume.kubernetes.claim_uid
        assert claim["status"]["phase"] == "Bound"
        claims[claim["metadata"]["name"]] = (claim["metadata"]["uid"], claim["spec"]["volumeName"])
    return claims


async def _committed_history(client: Client, session_id: UUID) -> list[event_log_pb2.EventEntry]:
    watermark = (await client.session_summary(session_id)).committed_cursor
    reader = SessionEventReader(client, session_id)
    async with asyncio.timeout(TURN_SECONDS):
        while reader.cursor < watermark:
            await reader.read_page()
            if reader.cursor < watermark:
                await reader.wait_for_next_page()
    return [entry for entry in reader.entries if entry.cursor <= watermark]


@dataclass
class _ResumeRun:
    """One Environment's Sessions through a suspend/resume, checked and recorded at each step.

    Each test plays the model itself.
    """

    cluster: Cluster
    client: Client
    dispatcher: SessionDispatcherClient
    control: EnvironmentControlClient
    view: environment_service_pb2.EnvironmentDescriptor
    backend: Backend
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
        control: EnvironmentControlClient,
        environments: Environments,
        *,
        backend: Backend,
    ) -> _ResumeRun:
        view = await environments(f"systest-resume-{backend.name}-{uuid4().hex[:8]}", backend=backend)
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
            backend=backend,
            original_incarnation=incarnation,
            original_credential=credential,
            storage_volumes=await _storage_volumes(cluster, view),
        )
        run.save()
        return run

    @property
    def pod_name(self) -> str:
        """The Environment's current Pod: a Pod Environment's every incarnation keeps its name, a VM's launcher does not."""
        assert self.view.kubernetes_diagnostics.HasField("pod")
        return self.view.kubernetes_diagnostics.pod.name

    async def create(self, harness: session_pb2.Harness, *, cwd: str, instructions: str = "") -> Agent:
        """A Session on the first model the deployment offers `harness`, with no native process yet."""
        agent = await Agent.create(
            self.client,
            self.dispatcher,
            environment=self.view,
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
                    (row for row in await self._host_sessions() if row.session_id == str(agent.session_id)), None
                )
                assert reserved is not None, "Dispatcher accepted a Session before the Runtime reserved it"
                assert reserved.WhichOneof("host") == "environment_hosted"
                assert reserved.environment_hosted.harness.state != harness_host_pb2.HarnessAttachment.STATE_ATTACHED
                diagnostics = await self.client.runtime_diagnostics(self.view)
                assert not any(
                    str(agent.session_id) in process.assigned_session_ids for process in diagnostics.processes
                ), "CreateSession unexpectedly started a native harness"
        self.agents[harness] = agent
        return agent

    async def seeded(self, harness: session_pb2.Harness, seed: Turn) -> None:
        """Check the seed turn and the native session it started."""
        assert seed.input_confirmed, f"{session_pb2.Harness.Name(harness)} did not confirm the seed input"
        agent = self.agents[harness]
        self.seeded_history[harness] = await history_through_turn(self.client, agent.session_id, completed_turns=1)
        snapshot = await self.client.runtime_diagnostics(self.view)
        ready = next(row for row in await self._host_sessions() if row.session_id == str(agent.session_id))
        assert ready.environment_hosted.harness.state == harness_host_pb2.HarnessAttachment.STATE_ATTACHED
        assert not ready.active_turn_id
        assert not ready.pending_commands
        assert any(ready.session_id in process.assigned_session_ids for process in snapshot.processes)

    async def suspend_and_resume(self) -> None:
        """Suspend until the old Pod is gone, resume, and check what the new runner holds."""
        with tracer.start_as_current_span(
            "system_test.environment.suspend_resume",
            attributes={"environment.name": self.view.name, "environment.uid": str(self.view.uid)},
        ):
            assert len({agent.session_id for agent in self.agents.values()}) == len(self.agents)
            await self.client.suspend_environment(self.view)
            await wait_until_suspended_without_pod(self.client, self.view)
            assert await _storage_volumes(self.cluster, self.view) == self.storage_volumes
            for harness, agent in self.agents.items():
                self.suspended_history[harness] = await _committed_history(self.client, agent.session_id)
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
            await self.client.resume_environment(self.view)

            resumed = await wait_until_running(self.client, self.view)
            assert resumed.uid == self.view.uid
            assert resumed.kubernetes_diagnostics.HasField("pod")
            assert resumed.kubernetes_diagnostics.pod.uid != self.original_incarnation
            assert await _storage_volumes(self.cluster, self.view) == self.storage_volumes
            self.view = resumed
            self.resumed_incarnation = resumed.kubernetes_diagnostics.pod.uid
            self.checks.append("same_environment_new_incarnation_same_volumes")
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
            assert {row.session_id for row in sessions} == {str(agent.session_id) for agent in self.agents.values()}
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
        destination = identity_pb2.EnvironmentDestination(target=identity_pb2.EnvironmentTarget(uid=self.view.uid))
        return await self.control.runner(destination).list_sessions(
            expected_incarnation_uid=self.view.kubernetes_diagnostics.pod.uid
        )

    async def continued(self, harness: session_pb2.Harness, turn: Turn) -> None:
        """Check the first turn after the resume: the native session resumed and the journal continued."""
        harness_name = session_pb2.Harness.Name(harness)
        assert turn.resumed, f"{harness_name} did not report native session resume"
        assert turn.input_confirmed, f"{harness_name} did not confirm the resumed input"
        agent = self.agents[harness]
        history = await history_through_turn(self.client, agent.session_id, completed_turns=2)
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
                "session_id": str(agent.session_id),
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
            "environment": self.view.name,
            "backend": self.backend.name,
            "storage_volumes": self.storage_volumes,
            "old_incarnation": self.original_incarnation,
            "new_incarnation": self.resumed_incarnation,
            "old_credential": self.original_credential,
            "new_credential": self.resumed_credential,
            "session_ids_by_harness": {
                session_pb2.Harness.Name(harness): str(agent.session_id) for harness, agent in self.agents.items()
            },
            "sessions": self.sessions,
            "checks": self.checks,
            "passed": self.passed,
        }
        (undeclared_outputs_dir() / f"{self.backend.name}-resume.json").write_text(
            json.dumps(evidence, indent=2) + "\n"
        )


def _marker(harness: session_pb2.Harness) -> str:
    return f"{session_pb2.Harness.Name(harness)}-{uuid4().hex}"


async def two_harness_sessions_keep_their_context_after_environment_suspend_resume(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    control: EnvironmentControlClient,
    environments: Environments,
    scripted: ScriptedUpstream,
    executor: Executor,
) -> None:
    """One replacement of the Environment's Pod, or of a VM's launcher, exercises both native stores.

    Codex also keeps its standing instructions when the replacement resumes its thread.
    """
    cwd = executor.cwd
    run = await _ResumeRun.start(cluster, client, dispatcher, control, environments, backend=executor.backend)
    instructions = {session_pb2.HARNESS_CLAUDE: "", session_pb2.HARNESS_CODEX: STANDING_INSTRUCTIONS}
    markers = {harness: _marker(harness) for harness in instructions}
    models = {harness: scripted.model(run.view.uid, harness) for harness in markers}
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

    run.checks.append("standing_instructions_retained_after_suspend_resume")
    run.passed = True
    run.save()


def _assert_standing_instructions(request: ModelRequest[Any]) -> None:
    assert STANDING_INSTRUCTIONS in request.system_text
    assert PLATFORM_INSTRUCTIONS in request.system_text
