"""Check completed turns and workload identity across service rolls."""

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
from agentplane.system_tests.driver.native_platform import NativePlatformClients, native_dispatcher_client
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session import Session
from agentplane.system_tests.driver.session_spec import environment_session_spec
from agentplane.testing.scripted_model import Text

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
    receive_inbox_notice: Callable[[], Awaitable[None]]


@asynccontextmanager
async def live_workload_session(
    cluster: Cluster,
    platform: NativePlatformClients,
    create: Sandboxes,
    scripted: ScriptedUpstream,
    *,
    sandbox_prefix: str,
    reconnect_egress: bool = False,
    check_history_workload: bool = False,
    reconnect_dispatcher: bool = False,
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
        view.name, view.uid, harness=harness, model=LOCAL_MODEL_MODELS[harness].id, cwd="/state/workspaces/work"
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
        # Actions resolves the caller through PolicyService, which the reader roll replaces.
        read_actions = read_after_roll if after_roll else cli
        read_sessions = read_after_roll if after_roll and reconnect_dispatcher else cli
        async with asyncio.TaskGroup() as reads:
            rules_read = reads.create_task(read_rules("egress", "rules"))
            policy_read = reads.create_task(read_actions("actions", "policy"))
            sessions_read = reads.create_task(read_sessions("session-dispatcher", "list"))
        expected_identity = {"name": subject.name, "uid": subject.uid}
        rules = rules_read.result()
        assert isinstance(rules, dict)
        assert rules["identity"] == expected_identity
        policy = policy_read.result()
        assert isinstance(policy, dict)
        assert policy["identity"] == expected_identity
        sessions = sessions_read.result()
        assert isinstance(sessions, dict)
        (current,) = [row for row in sessions["sessions"] if row["sessionId"] == str(session.session_id)]
        assert current["identity"] == expected_identity

    async def check_incarnation(*, after_roll: bool = False) -> None:
        # A new CLI channel exercises the workload SVID after the serving Pod is replaced.
        # The fixture's service-authenticated port-forward remains pinned to the original Pod.
        async def read_environment(*args: str) -> object:
            if after_roll:
                # PolicyService can need a leader election before the Environments watches recover.
                return await read_after_roll(*args, timeout_s=_ENVIRONMENT_READ_RECONNECT_TIMEOUT)
            return await cli(*args)

        target = {"name": view.name, "uid": view.uid}
        async with asyncio.TaskGroup() as reads:
            page_read = reads.create_task(read_environment("environments", "list"))
            current_read = reads.create_task(read_environment("environments", "get", target["name"], target["uid"]))
            credential_read = reads.create_task(credential_id())
        page = page_read.result()
        assert isinstance(page, dict)
        assert [{"name": row["name"], "uid": row["uid"]} for row in page["items"]] == [target]
        current = current_read.result()
        assert isinstance(current, dict)
        assert {"name": current["name"], "uid": current["uid"]} == target
        assert current["identity_name"] == subject.name
        assert current["kubernetes_diagnostics"]["pod"]["uid"] == pod.uid
        assert credential_read.result() == id_before

    async def check_workload(*, after_roll: bool = False) -> None:
        async with asyncio.TaskGroup() as reads:
            reads.create_task(check_incarnation(after_roll=after_roll))
            reads.create_task(probe_workload_routes(after_roll=after_roll))

    await check_workload()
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
    if check_history_workload:
        app_resources = await cluster.kubectl(
            "get", "deployment/app", "service/app", "--ignore-not-found", "-o", "name"
        )
        assert not app_resources, app_resources
        summary = await cli("history", "get-session-summary", str(session.session_id))
        assert isinstance(summary, dict)
        assert summary["sessionId"] == str(session.session_id)

    async def check_next_turn(command_id: str, prompt: str) -> None:
        nonlocal session
        await check_workload(after_roll=True)
        previous_cursor = session.cursor
        async with (
            native_dispatcher_client(cluster)
            if reconnect_dispatcher
            else nullcontext(platform.dispatcher) as dispatcher
        ):
            if reconnect_dispatcher:
                # A fixture port-forward stays pinned to the original serving Pod after a roll.
                # The History Deployment stays up throughout this scenario.
                session = Session(
                    dispatcher,
                    platform.history,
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
        if check_history_workload:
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

    async def receive_inbox_notice() -> None:
        previous_cursor = session.cursor
        async with asyncio.TaskGroup() as turns:
            turns.create_task(session.next_turn())
            request = await model.request()
            await model.reply(request, Text("Received the inbox notice."))
            assert any("Agentplane inbox notice: " in text for text in request.user_texts)

        history = await platform.history.read_session_events(
            str(session.session_id), after_cursor=previous_cursor, limit=1000
        )
        (notice,) = [
            row.event.command_admitted.command
            for row in history.entries
            if row.event.HasField("command_admitted") and row.event.command_admitted.command.HasField("submit_input")
        ]
        assert notice.submit_input.text.startswith("Agentplane inbox notice: ")
        command_ids.append(notice.command_id)

    yield LiveWorkloadSession(view.name, pod.name, session.session_id, check_next_turn, receive_inbox_notice)

    await check_incarnation(after_roll=True)
    retained = await platform.history.read_session_events(str(session.session_id), limit=1000)
    assert list(retained.entries[: len(prefix.entries)]) == list(prefix.entries)
    admitted = [
        row.event.command_admitted.command.command_id
        for row in retained.entries
        if row.event.HasField("command_admitted") and row.event.command_admitted.command.HasField("submit_input")
    ]
    assert admitted == command_ids
