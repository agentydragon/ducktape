"""Roll the egress and inference readers with a running fixture Sandbox and Session."""

import json
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from uuid import uuid4

import yaml

from agentplane.proto import session_pb2
from agentplane.system_tests.deployment.local_models import LOCAL_MODEL_MODELS
from agentplane.system_tests.driver.action_cli import CLI
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.native_platform import NativePlatformClients
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session import Session
from agentplane.system_tests.driver.session_spec import environment_session_spec

# gazelle:include_dep @pypi//protobuf

_POLICY_CONTROLLER = "deployment/policy-controller"


async def _rolled(cluster: Cluster, deployment: str) -> None:
    await cluster.kubectl("rollout", "status", deployment, "--timeout=120s")


async def _policy_pods(cluster: Cluster) -> set[str]:
    pods = json.loads(
        await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=policy-controller", "-o", "json")
    )
    return {pod["metadata"]["uid"] for pod in pods["items"] if not pod["metadata"].get("deletionTimestamp")}


@asynccontextmanager
async def _overlapping_policy_replicas(cluster: Cluster) -> AsyncIterator[Callable[[], Awaitable[None]]]:
    original = json.loads(await cluster.kubectl("get", _POLICY_CONTROLLER, "-o", "json"))["spec"]

    async def apply(replicas: int, strategy: dict[str, object]) -> None:
        await cluster.kubectl(
            "patch",
            _POLICY_CONTROLLER,
            "--type=json",
            "-p",
            json.dumps(
                [
                    {"op": "replace", "path": "/spec/replicas", "value": replicas},
                    {"op": "replace", "path": "/spec/strategy", "value": strategy},
                ]
            ),
        )
        await _rolled(cluster, _POLICY_CONTROLLER)

    async def restore() -> None:
        await apply(original["replicas"], original["strategy"])

    try:
        await apply(2, {"type": "RollingUpdate", "rollingUpdate": {"maxUnavailable": 0, "maxSurge": 1}})
        yield restore
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


@asynccontextmanager
async def _roll_settings(
    cluster: Cluster, deployment: str, config_map: str, filename: str, updates: dict[str, object]
) -> AsyncIterator[None]:
    resource = f"deployment/{deployment}"
    original = json.loads(await cluster.kubectl("get", "configmap", config_map, "-o", "json"))
    settings = yaml.safe_load(original["data"][filename])
    assert updates.keys().isdisjoint(settings), "this test needs the initial direct reader configuration"
    volumes = json.loads(await cluster.kubectl("get", resource, "-o", "json"))["spec"]["template"]["spec"]["volumes"]
    (slot,) = [i for i, volume in enumerate(volumes) if volume.get("configMap", {}).get("name") == config_map]
    # Each replacement must start with these settings. An in-place ConfigMap edit could leave the
    # kubelet serving its cached version while a replacement starts.
    replacement = f"{config_map}-roll-{uuid4().hex[:8]}"
    await cluster.kubectl(
        "create",
        "-f",
        "-",
        body={
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": replacement},
            "immutable": True,
            "data": {**original["data"], filename: yaml.safe_dump(settings | updates)},
        },
    )

    async def apply(name: str) -> None:
        await cluster.kubectl(
            "patch",
            resource,
            "--type=json",
            "-p",
            json.dumps(
                [{"op": "replace", "path": f"/spec/template/spec/volumes/{slot}/configMap/name", "value": name}]
            ),
        )
        await _rolled(cluster, resource)

    async def restore() -> None:
        await apply(config_map)
        await cluster.kubectl("delete", "configmap", replacement)

    try:
        await apply(replacement)
        yield
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


async def live_session_continues_after_the_reader_roll(
    cluster: Cluster, platform: NativePlatformClients, create: Sandboxes, scripted: ScriptedUpstream
) -> None:
    async with _overlapping_policy_replicas(cluster) as restore_policy_replicas:
        view = await create(f"systest-workload-reader-{uuid4().hex[:8]}")
        pod = view.kubernetes_diagnostics.pod
        assert pod.name
        assert pod.uid
        subject = await sandbox_identity(cluster, view)
        harness = session_pb2.HARNESS_CODEX
        model = scripted.model(pod.name, harness)
        id_before = await cluster.kubectl(
            "get", "workloadcredential", view.target.name, "-o", "jsonpath={.status.credentialID}"
        )
        assert id_before

        session = await Session.create(
            platform.dispatcher,
            platform.history,
            session_id=uuid4(),
            identity=subject,
            spec=environment_session_spec(
                view.target.name,
                view.target.uid,
                harness=harness,
                model=LOCAL_MODEL_MODELS[harness].id,
                cwd="/state/work",
            ),
        )

        async def probe_workload_routes() -> None:
            async def cli(*args: str) -> object:
                return json.loads(
                    await cluster.exec(pod.name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER)
                )

            rules = await cli("egress", "rules")
            assert isinstance(rules, dict)
            assert rules["identity"] == {"name": subject.name, "uid": subject.uid}
            await cluster.exec(pod.name, CLI, "actions", "list", container=ENVIRONMENT_RUNTIME_CONTAINER)
            sessions = await cli("session-dispatcher", "list")
            assert isinstance(sessions, dict)
            (current,) = [row for row in sessions["sessions"] if row["sessionId"] == str(session.session_id)]
            assert current["identity"] == {"name": subject.name, "uid": subject.uid}

        await probe_workload_routes()
        await drive_scripted_turn(
            session,
            command_id="before-reader-roll",
            prompt="Record one marker in the workspace.",
            model=model,
            shell_command="printf 'once\\n' >> reader-roll-marker",
            shell_call_id="write-marker",
            response="Recorded the marker.",
        )
        prefix = await platform.history.read_session_events(str(session.session_id), limit=1000)

        async def check_incarnation() -> None:
            current = await platform.environment.get_environment(view.target)
            assert current.kubernetes_diagnostics.pod.uid == pod.uid
            assert id_before == await cluster.kubectl(
                "get", "workloadcredential", view.target.name, "-o", "jsonpath={.status.credentialID}"
            )

        async def check_next_turn(command_id: str, prompt: str) -> None:
            await check_incarnation()
            await probe_workload_routes()
            turn, _ = await drive_scripted_turn(
                session,
                command_id=command_id,
                prompt=prompt,
                model=model,
                shell_command="test $(wc -l < reader-roll-marker) -eq 1 && cat reader-roll-marker",
                shell_call_id=f"read-marker-{command_id}",
                response="Read the marker.",
            )
            assert turn.input_confirmed
            assert "once" in turn.tool_outputs[-1].splitlines()
            await session.assert_completed_summary()

        # Roll the staged server with the Session already running and the clients still on their
        # direct readers. Then enable the first pair of clients using the same credential.
        previous_policy_pods = await _policy_pods(cluster)
        assert len(previous_policy_pods) == 2
        choose_policy: dict[str, object] = {"resolve_workloads_via_policy_service": True}
        async with _roll_settings(
            cluster,
            "policy-controller",
            "policy-controller-settings",
            "config.yaml",
            {"workload_reader_services": ["spiffe://agentplane/egress-proxy", "spiffe://agentplane/llm-ingress"]},
        ):
            replacements = await _policy_pods(cluster)
            assert len(replacements) == 2
            assert previous_policy_pods.isdisjoint(replacements)
            await check_next_turn("after-policy-roll", "Read the marker after the PolicyService rollout.")
            # The RBE kernel lacks the iptables statistic extension k3s uses for multiple
            # Service endpoints. Restore the fixture replica count before the client roll to
            # exercise a fresh PolicyService connection through the stable Service address.
            await restore_policy_replicas()
            async with (
                _roll_settings(cluster, "egress", "egress-go-settings", "settings.yaml", choose_policy),
                _roll_settings(cluster, "llm-ingress", "llm-ingress-settings", "settings.yaml", choose_policy),
            ):
                await check_next_turn("after-reader-roll", "Read the marker after the reader rollout.")

        retained = await platform.history.read_session_events(str(session.session_id), limit=1000)
        assert list(retained.entries[: len(prefix.entries)]) == list(prefix.entries)
        admitted = [
            row.event.command_admitted.command.command_id
            for row in retained.entries
            if row.event.HasField("command_admitted") and row.event.command_admitted.command.HasField("submit_input")
        ]
        assert admitted == ["before-reader-roll", "after-policy-roll", "after-reader-roll"]
