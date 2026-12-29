"""A live Session keeps its Sandbox Pod, workspace and History through a Dispatcher roll."""

import json
from datetime import UTC, datetime
from uuid import uuid4

from agentplane.app.testing.client import Client
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.agent import Agent, scripted_turn_with_admission_and_history
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import native_client
from agentplane.system_tests.driver.environment import POD_TEMPLATE, Environments
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.testing.retry import assertion_attempts

_DEPLOYMENT = "deployment/sessions"
_OVERLAP_SECONDS = 90


async def _ready_template_hashes(cluster: Cluster) -> set[str]:
    pods = json.loads(await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=sessions", "-o", "json"))
    return {
        pod["metadata"]["labels"]["pod-template-hash"]
        for pod in pods["items"]
        if not pod["metadata"].get("deletionTimestamp")
        and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions", []))
    }


async def _roll_with_overlap(cluster: Cluster) -> None:
    """Replace the Dispatcher Pod, keeping the old one until a Ready replacement serves beside it."""
    original = json.loads(await cluster.kubectl("get", _DEPLOYMENT, "-o", "json"))["spec"].get("minReadySeconds")
    (before,) = await _ready_template_hashes(cluster)

    async def release_overlap() -> None:
        await cluster.kubectl(
            "patch", _DEPLOYMENT, "--type=merge", "-p", json.dumps({"spec": {"minReadySeconds": original}})
        )

    # A Ready replacement is not Available until minReadySeconds pass, so the rollout keeps the old Pod.
    restart = {"kubectl.kubernetes.io/restartedAt": datetime.now(UTC).isoformat()}
    patch = {"spec": {"minReadySeconds": _OVERLAP_SECONDS, "template": {"metadata": {"annotations": restart}}}}
    await cluster.kubectl("patch", _DEPLOYMENT, "--type=merge", "-p", json.dumps(patch))
    try:
        async for attempt in assertion_attempts(timeout=_OVERLAP_SECONDS, interval=0.25, reraise=True):
            with attempt:
                ready = await _ready_template_hashes(cluster)
                assert before in ready, "the old Dispatcher Pod stopped before its replacement was Ready"
                assert len(ready) == 2, "old and new Dispatcher Pods were not Ready together"
    except BaseException as error:
        await cleanup_without_masking(error, release_overlap)
        raise
    await release_overlap()
    await cluster.wait_for_rollout(_DEPLOYMENT)


async def a_live_session_continues_through_a_dispatcher_roll(
    cluster: Cluster,
    base_url: str,
    token: str,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandboxes: Environments,
    harness: session_pb2.Harness,
    offered_model: str,
    scripted: ScriptedUpstream,
) -> None:
    view = await sandboxes(f"systest-dispatcher-roll-{uuid4().hex[:8]}", template=POD_TEMPLATE)
    pod = view.kubernetes_diagnostics.pod
    agent = await Agent.create(client, dispatcher, environment=view, harness=harness, model=offered_model)
    model = scripted.model(view.uid, harness)
    _, before_roll, _ = await scripted_turn_with_admission_and_history(
        client,
        agent,
        model=model,
        command_id=f"before-roll-{uuid4().hex[:8]}",
        prompt="Record one marker in the workspace.",
        shell_command="printf 'once\\n' >> roll-marker",
        shell_call_id="write-marker",
        response="Recorded the marker.",
    )

    await _roll_with_overlap(cluster)
    # A port-forward stays pinned to the Pod it first reached, and the case's App client reads
    # Sessions through its own forward. Both reached the Pod the roll replaced.
    async with (
        native_client(cluster) as rolled,
        Client.connect(base_url=base_url, token=token, dispatcher=rolled) as rolled_client,
    ):
        agent.reconnect(rolled_client, rolled)
        turn, after_roll, _ = await scripted_turn_with_admission_and_history(
            rolled_client,
            agent,
            model=model,
            command_id=f"after-roll-{uuid4().hex[:8]}",
            prompt="Read the marker after the Dispatcher roll.",
            history_turns=2,
            shell_command="test $(wc -l < roll-marker) -eq 1 && cat roll-marker",
            shell_call_id="read-marker",
            response="Read the marker.",
        )

    # One line: the roll replayed no command.
    assert "once" in turn.tool_outputs[-1].splitlines()
    retained = [entry.SerializeToString() for entry in after_roll[: len(before_roll)]]
    assert retained == [entry.SerializeToString() for entry in before_roll]
    current = await client.get_environment(view)
    assert current.kubernetes_diagnostics.pod.uid == pod.uid, "the Dispatcher roll replaced the Sandbox Pod"


# gazelle:include_dep @pypi//protobuf
