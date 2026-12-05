"""Check completed turns and workload identity across a fixture-local handoff."""

import asyncio
import json
import logging
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, nullcontext
from dataclasses import dataclass
from uuid import UUID, uuid4

from tenacity import AsyncRetrying, before_sleep_log, retry_if_exception, wait_fixed

from agentplane.proto import session_pb2
from agentplane.system_tests.deployment.local_models import LOCAL_MODEL_MODELS
from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.native_platform import (
    NativePlatformClients,
    native_dispatcher_client,
    native_environment_client,
    native_history_client,
)
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session import Session
from agentplane.system_tests.driver.session_spec import environment_session_spec

# gazelle:include_dep @pypi//protobuf

_RUNTIME_CREDENTIAL_LABEL = "agentplane.allegedly.works/environment-runtime-credential"
_READ_RECONNECT_TIMEOUT = 10
_ENVIRONMENT_READ_RECONNECT_TIMEOUT = 60
_LOG = logging.getLogger(__name__)


@dataclass(frozen=True)
class LiveWorkloadSession:
    sandbox_name: str
    pod_name: str
    session_id: UUID
    check_next_turn: Callable[[str, str], Awaitable[None]]


@asynccontextmanager
async def live_workload_session(
    cluster: Cluster,
    platform: NativePlatformClients,
    create: Sandboxes,
    scripted: ScriptedUpstream,
    *,
    sandbox_prefix: str,
    reconnect_egress: bool = False,
    reconnect_history: bool = False,
    reconnect_environment: bool = False,
    reconnect_dispatcher: bool = False,
    probe_environment: bool = False,
) -> AsyncIterator[LiveWorkloadSession]:
    """Complete a turn, then yield the running workload and a checked next-turn operation."""
    view = await create(f"{sandbox_prefix}-{uuid4().hex[:8]}")
    pod = view.kubernetes_diagnostics.pod
    assert pod.name
    assert pod.uid
    subject = await sandbox_identity(cluster, view)
    harness = session_pb2.HARNESS_CODEX
    model = scripted.model(pod.name, harness)

    async def credential_id() -> str:
        # The running Pod carries this label even when the registration moves off Kubernetes.
        data = json.loads(await cluster.kubectl("get", "pod", pod.name, "-o", "json"))
        value = data["metadata"]["labels"][_RUNTIME_CREDENTIAL_LABEL]
        assert isinstance(value, str)
        assert value
        return value

    id_before = await credential_id()

    spec = environment_session_spec(
        view.target.name, view.target.uid, harness=harness, model=LOCAL_MODEL_MODELS[harness].id, cwd="/state/work"
    )
    session = await Session.create(
        platform.dispatcher, platform.history, session_id=uuid4(), identity=subject, spec=spec
    )

    async def cli(*args: str) -> object:
        return json.loads(await cluster.exec(pod.name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER))

    async def read_after_roll(*args: str, timeout_s: int = _READ_RECONNECT_TIMEOUT) -> object:
        # Only retry reads while the existing sidecar reconnects; a submitted turn is not replayed.
        async with asyncio.timeout(timeout_s):
            return await AsyncRetrying(
                retry=retry_if_exception(
                    lambda error: isinstance(error, RuntimeError) and '"code":"UNAVAILABLE"' in str(error)
                ),
                wait=wait_fixed(0.25),
                before_sleep=before_sleep_log(_LOG, logging.WARNING),
                reraise=True,
            )(cli, *args)

    async def probe_workload_routes(*, after_roll: bool = False) -> None:
        read_rules = read_after_roll if after_roll and reconnect_egress else cli
        rules = await read_rules("egress", "rules")
        assert isinstance(rules, dict)
        expected_identity = {"name": subject.name, "uid": subject.uid}
        assert rules["identity"] == expected_identity
        # Actions resolves the caller through PolicyService, which rolls during both handoff scenarios.
        read_actions = read_after_roll if after_roll else cli
        policy = await read_actions("actions", "policy")
        assert isinstance(policy, dict)
        assert policy["identity"] == expected_identity
        read_sessions = read_after_roll if after_roll and reconnect_dispatcher else cli
        sessions = await read_sessions("session-dispatcher", "list")
        assert isinstance(sessions, dict)
        (current,) = [row for row in sessions["sessions"] if row["sessionId"] == str(session.session_id)]
        assert current["identity"] == expected_identity

    async def check_incarnation(*, after_roll: bool = False) -> None:
        if probe_environment:
            # A new CLI channel exercises the workload SVID after the serving Pod is replaced.
            # The fixture's service-authenticated port-forward remains pinned to the original Pod.
            async def read_environment(*args: str) -> object:
                if after_roll:
                    # PolicyService can need a leader election before the Environments watches recover.
                    return await read_after_roll(*args, timeout_s=_ENVIRONMENT_READ_RECONNECT_TIMEOUT)
                return await cli(*args)

            target = {"namespace": view.target.namespace, "name": view.target.name, "uid": view.target.uid}
            page = await read_environment("environments", "list")
            assert isinstance(page, dict)
            assert [row["target"] for row in page["items"]] == [target]
            current = await read_environment("environments", "get", target["namespace"], target["name"], target["uid"])
            assert isinstance(current, dict)
            assert current["target"] == target
            assert current["identity_name"] == subject.name
            assert current["kubernetes_diagnostics"]["pod"]["uid"] == pod.uid
        else:
            async with (
                native_environment_client(cluster)
                if after_roll and reconnect_environment
                else nullcontext(platform.environment)
            ) as environment:
                descriptor = await environment.get_environment(view.target)
            assert descriptor.kubernetes_diagnostics.pod.uid == pod.uid
        assert await credential_id() == id_before

    if probe_environment:
        await check_incarnation()
    await probe_workload_routes()
    command_ids = ["before-migration"]
    baseline, _ = await drive_scripted_turn(
        session,
        command_id=command_ids[0],
        prompt="Record one marker in the workspace.",
        model=model,
        shell_command="printf 'once\\n' >> migration-marker",
        shell_call_id="write-marker",
        response="Recorded the marker.",
    )
    assert baseline.input_confirmed
    prefix = await platform.history.read_session_events(str(session.session_id), limit=1000)
    if reconnect_history:
        app_resources = await cluster.kubectl(
            "get", "deployment/app", "service/app", "--ignore-not-found", "-o", "name"
        )
        assert not app_resources, app_resources
        summary = await cli("history", "get-session-summary", str(session.session_id))
        assert isinstance(summary, dict)
        assert summary["sessionId"] == str(session.session_id)

    async def check_next_turn(command_id: str, prompt: str) -> None:
        nonlocal session
        await check_incarnation(after_roll=True)
        await probe_workload_routes(after_roll=True)
        previous_cursor = session.cursor
        async with (
            native_history_client(cluster) if reconnect_history else nullcontext(platform.history) as history,
            native_dispatcher_client(cluster)
            if reconnect_dispatcher
            else nullcontext(platform.dispatcher) as dispatcher,
        ):
            if reconnect_history or reconnect_dispatcher:
                # A fixture port-forward stays pinned to the original serving Pod after a roll.
                session = Session(
                    dispatcher,
                    history,
                    session_id=session.session_id,
                    environment=spec.placement.environment_hosted.environment,
                    cursor=previous_cursor,
                )
            turn, _ = await drive_scripted_turn(
                session,
                command_id=command_id,
                prompt=prompt,
                model=model,
                shell_command="test $(wc -l < migration-marker) -eq 1 && cat migration-marker",
                shell_call_id=f"read-marker-{command_id}",
                response="Read the marker.",
            )
            assert turn.input_confirmed
            assert "once" in turn.tool_outputs[-1].splitlines()
            await session.assert_completed_summary()
        if reconnect_history:
            archive = await read_after_roll(
                "history",
                "read-session-events",
                str(session.session_id),
                "--after",
                str(previous_cursor),
                "--limit",
                "1000",
            )
            assert isinstance(archive, dict)
            (terminal,) = [entry for entry in archive["entries"] if int(entry["cursor"]) == session.cursor]
            assert terminal["event"]["turnCompleted"]["status"] == "TURN_STATUS_COMPLETED"
        command_ids.append(command_id)

    yield LiveWorkloadSession(view.target.name, pod.name, session.session_id, check_next_turn)

    await check_incarnation(after_roll=True)
    async with native_history_client(cluster) if reconnect_history else nullcontext(platform.history) as history:
        retained = await history.read_session_events(str(session.session_id), limit=1000)
    assert list(retained.entries[: len(prefix.entries)]) == list(prefix.entries)
    admitted = [
        row.event.command_admitted.command.command_id
        for row in retained.entries
        if row.event.HasField("command_admitted") and row.event.command_admitted.command.HasField("submit_input")
    ]
    assert admitted == command_ids
