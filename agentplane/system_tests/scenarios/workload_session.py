"""Check completed turns and workload identity across a fixture-local handoff."""

import asyncio
import json
import logging
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, nullcontext
from uuid import uuid4

from tenacity import AsyncRetrying, before_sleep_log, retry_if_exception, wait_fixed

from agentplane.proto import session_pb2
from agentplane.system_tests.deployment.local_models import LOCAL_MODEL_MODELS
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.native_platform import NativePlatformClients, native_history_client
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session import Session
from agentplane.system_tests.driver.session_spec import environment_session_spec

# gazelle:include_dep @pypi//protobuf

_RUNTIME_CREDENTIAL_LABEL = "agentplane.allegedly.works/environment-runtime-credential"
_EGRESS_RECONNECT_TIMEOUT = 10
_LOG = logging.getLogger(__name__)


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
) -> AsyncIterator[tuple[str, Callable[[str, str], Awaitable[None]], Callable[[], Awaitable[None]]]]:
    """Complete a turn and create a subscription before yielding probes for the running Session."""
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

    async def probe_workload_routes(*, after_roll: bool = False) -> None:
        rules: object
        if after_roll and reconnect_egress:
            # Retry only a transient read failure while the existing sidecar reconnects.
            async with asyncio.timeout(_EGRESS_RECONNECT_TIMEOUT):
                rules = await AsyncRetrying(
                    retry=retry_if_exception(
                        lambda error: isinstance(error, RuntimeError) and '"code":"UNAVAILABLE"' in str(error)
                    ),
                    wait=wait_fixed(0.25),
                    before_sleep=before_sleep_log(_LOG, logging.WARNING),
                    reraise=True,
                )(cli, "egress", "rules")
        else:
            rules = await cli("egress", "rules")
        assert isinstance(rules, dict)
        assert rules["identity"] == {"name": subject.name, "uid": subject.uid}
        await cluster.exec(pod.name, CLI, "actions", "list", container=ENVIRONMENT_RUNTIME_CONTAINER)
        sessions = await cli("session-dispatcher", "list")
        assert isinstance(sessions, dict)
        (current,) = [row for row in sessions["sessions"] if row["sessionId"] == str(session.session_id)]
        assert current["identity"] == {"name": subject.name, "uid": subject.uid}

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
    # The fixture exposes the orchestration catalog. The subscription only needs an owned request.
    action = await cli(
        *submission("orchestration_v1", "list_launch_presets", {}, title="List launch presets", wait=False)
    )
    assert isinstance(action, dict)
    request_id = action["id"]
    subscription_key = str(uuid4())
    subscription_request = {
        "sessionId": str(session.session_id),
        "idempotencyKey": subscription_key,
        # This probe reads the subscription without replaying Action events into the scripted Session.
        "source": {"actions": {"requestId": request_id, "afterSequence": 2147483647}},
    }
    subscription = json.loads(
        await cluster.exec(
            pod.name,
            "sh",
            "-c",
            'printf "%s" "$1" | "$2" --json notifications subscribe create --request-file -',
            "subscribe",
            json.dumps(subscription_request),
            CLI,
            container=ENVIRONMENT_RUNTIME_CONTAINER,
        )
    )
    subscription_id = subscription["id"]

    async def check_incarnation() -> None:
        current = await platform.environment.get_environment(view.target)
        assert current.kubernetes_diagnostics.pod.uid == pod.uid
        assert await credential_id() == id_before

    async def check_subscription() -> None:
        await check_incarnation()
        current = await cli("notifications", "subscription", subscription_id)
        assert isinstance(current, dict)
        assert current["id"] == subscription_id
        assert current["source"]["actions"]["requestId"] == request_id
        assert current["idempotencyKey"] == subscription_key
        assert not current.get("cancelled", False)

    async def check_next_turn(command_id: str, prompt: str) -> None:
        nonlocal session
        await check_incarnation()
        await probe_workload_routes(after_roll=True)
        previous_cursor = session.cursor
        async with native_history_client(cluster) if reconnect_history else nullcontext(platform.history) as history:
            if reconnect_history:
                # The old fixture port-forward is pinned to its deleted History Pod.
                session = Session(
                    platform.dispatcher,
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
            archive = await cli(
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

    await check_subscription()
    yield view.target.name, check_next_turn, check_subscription

    await check_incarnation()
    async with native_history_client(cluster) if reconnect_history else nullcontext(platform.history) as history:
        retained = await history.read_session_events(str(session.session_id), limit=1000)
    assert list(retained.entries[: len(prefix.entries)]) == list(prefix.entries)
    admitted = [
        row.event.command_admitted.command.command_id
        for row in retained.entries
        if row.event.HasField("command_admitted") and row.event.command_admitted.command.HasField("submit_input")
    ]
    assert admitted == command_ids
