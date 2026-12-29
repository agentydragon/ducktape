"""Suspend a three-claim Pod and resume its native Session with only state and workspace."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import replace
from pathlib import Path
from uuid import uuid4

import pytest
import pytest_bazel
from google.protobuf import json_format
from kubernetes_asyncio import client

from agentplane.controlplane.environments.api import environment_service_pb2 as pb
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import (
    ENVIRONMENT,
    EnvironmentCluster,
    environment_cluster,
)
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    admitted,
    create_and_wait,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.env import config_pb2
from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.gateway import bind_incarnation, observe_incarnation
from agentplane.env.e2e.testing.model_config import model_config
from agentplane.env.e2e.testing.process_fixtures import RunnerProcess, pid1_container
from agentplane.environment_labels import ENVIRONMENT_LABEL, ENVIRONMENT_UID_LABEL
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls.config import ENVIRONMENT_CONTROLLER_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import event_pb2, session_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.native_gateway_fixtures import runtime_control
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.scripted_model import ScriptedModel, Text
from agentplane.x.native_contracts.history import recorded

# gazelle:include_dep @pypi//protobuf

_CLAIM = {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}}
_RUNTIME = f"{ENVIRONMENT}-runtime"


def _template(*, legacy: bool) -> pb.CreateEnvironmentTemplateRequest:
    # The retired runtimeVolume field is no longer admitted. Reproduce the
    # resulting old Pod explicitly, with the same PVC name and mount.
    mounts = [{"name": "state", "mountPath": "/state"}, {"name": "workspace", "mountPath": "/workspace"}]
    volumes = []
    if legacy:
        mounts.append({"name": "runtime", "mountPath": "/runtime"})
        volumes.append({"name": "runtime", "persistentVolumeClaim": {"claimName": _RUNTIME}})
    runner = {
        "name": "environment-runtime",
        "image": "example.invalid/runner:v1" if legacy else "example.invalid/runner:v2",
        "volumeMounts": mounts,
    }
    request = pb.CreateEnvironmentTemplateRequest(name="upgrade")
    json_format.ParseDict(
        {
            "pod": {"spec": {"containers": [runner], "volumes": volumes}},
            "stateVolume": {"name": "state", "layout": {"type": "DirectoryTree"}, "claim": _CLAIM},
            "workspaceVolume": {"name": "workspace", "layout": {"type": "DirectoryTree"}, "claim": _CLAIM},
        },
        request.spec,
    )
    return request


@pytest.fixture
async def environment(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[EnvironmentCluster]:
    async with environment_cluster(api_server, policy_controllers, template=_template(legacy=True)) as cluster:
        await client.CoreV1Api(api_server.api).create_namespaced_persistent_volume_claim(
            cluster.namespace,
            client.V1PersistentVolumeClaim(
                metadata=client.V1ObjectMeta(
                    name=_RUNTIME, labels={ENVIRONMENT_LABEL: cluster.name, ENVIRONMENT_UID_LABEL: cluster.uid}
                ),
                spec=client.V1PersistentVolumeClaimSpec(
                    access_modes=["ReadWriteOnce"],
                    resources=client.V1VolumeResourceRequirements(requests={"storage": "1Gi"}),
                ),
            ),
        )
        yield cluster


async def _claims(cluster: EnvironmentCluster) -> dict[str, str]:
    claims = await client.CoreV1Api(cluster.server.api).list_namespaced_persistent_volume_claim(cluster.namespace)
    assert all(not pvc.metadata.deletion_timestamp for pvc in claims.items)
    return {pvc.metadata.name: pvc.metadata.uid for pvc in claims.items}


@asynccontextmanager
async def _runner(
    cluster: EnvironmentCluster,
    gateway: DispatcherProcess,
    config: RunnerTestConfig,
    ingress: config_pb2.Endpoint,
    storage: Path,
    *,
    legacy: bool,
) -> AsyncIterator[tuple[RunnerProcess, config_pb2.EnvironmentRuntimeControl]]:
    # envtest has no kubelet. Back each actual Pod mount with a directory
    # selected by the API server's PVC UID, never by a reusable claim name.
    pod = await client.CoreV1Api(cluster.server.api).read_namespaced_pod(cluster.name, cluster.namespace)
    assert pod.metadata.uid == cluster.pod_uid
    claims = await _claims(cluster)
    volumes = {v.name: v.persistent_volume_claim.claim_name for v in pod.spec.volumes if v.persistent_volume_claim}
    mounts = {m.mount_path: volumes[m.name] for m in pod.spec.containers[0].volume_mounts if m.name in volumes}
    expected = {"/state": f"{cluster.name}-state", "/workspace": f"{cluster.name}-workspace"}
    if legacy:
        expected["/runtime"] = _RUNTIME
    assert mounts == expected
    assert set(volumes.values()) == set(expected.values())
    control = runtime_control(gateway, cluster, config.state_dir.parent)
    async with model_config() as endpoint:
        # Each Pod gets its own control credential, including after resume.
        command = launches.command(
            replace(config, launch=replace(config.launch, environment_identity=cluster.identity)),
            control=control,
            ingress=ingress,
            model_config_target=endpoint,
        )
        path = Path(command[2])
        settings = json_format.Parse(await asyncio.to_thread(path.read_text), config_pb2.Configuration())
        settings.state_dir = "/state"
        settings.workspace_root = "/workspace"
        if legacy:
            settings.runtime_dir = "/runtime"
        launches.write_configuration(path, settings)
        env = {**config.harness_environment, "ANTHROPIC_AUTH_TOKEN": launches.TOKEN, "OTEL_SDK_DISABLED": "true"}
        container = await asyncio.to_thread(pid1_container, command, config.state_dir.parent, env)
        for mount, name in mounts.items():
            backing = storage / claims[name]
            backing.mkdir(exist_ok=True)
            container.with_volume_mapping(str(backing), mount, mode="rw")
        await asyncio.to_thread(container.__enter__)
        process = RunnerProcess(container)
        primary: BaseException | None = None
        try:
            credentials = gateway.environment_service.channel_credentials(ENVIRONMENT_CONTROLLER_URI)
            await bind_incarnation(control, cluster.uid, cluster.pod_uid, credentials)
            await gateway.environment_service.wait_for_runner(gateway.environment_runtime_client(), cluster)
            yield process, control
        except BaseException as error:
            primary = error
            raise
        finally:
            try:
                try:
                    await process.stop()
                finally:
                    await process.close()
            except Exception as cleanup:
                if primary is None:
                    raise
                primary.add_note(f"Runner cleanup also failed: {cleanup!r}")


async def test_resume_without_runtime_volume(
    environment: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    model: ScriptedModel,
    config: RunnerTestConfig,
    ingress: config_pb2.Endpoint,
    tmp_path_factory: pytest.TempPathFactory,
) -> None:
    storage = tmp_path_factory.mktemp("claims")
    claims = await _claims(environment)
    assert set(claims) == {f"{environment.name}-state", f"{environment.name}-workspace", _RUNTIME}
    service = environment.site.service
    async with _runner(environment, gateway_service, config, ingress, storage, legacy=True) as (old, control):
        spec = launches.spec(session_pb2.HARNESS_CLAUDE, Path("/workspace/project"), environment.identity)
        session_id = await create_and_wait(dispatcher, spec, environment.execution_identity)
        first = await dispatcher.submit_input(session_id, str(uuid4()), "Remember APRICOT")
        await admitted(dispatcher, first)
        await model.reply(await model.request(), Text("ACK"))
        await recorded(history_service, session_id, 0)
        result = await asyncio.to_thread(
            old.container.get_wrapped_container().exec_run,
            ["sh", "-ec", "echo kept >/workspace/project/marker; echo retired >/runtime/marker"],
        )
        assert result.exit_code == 0, result.output

        # Hold the seal acknowledgement across the controller's Quiesce. The
        # exact old Pod must retain its credential while it is still flushing.
        credentials = gateway_service.environment_service.channel_credentials(ENVIRONMENT_CONTROLLER_URI)
        async with (
            asyncio.timeout(30),
            observe_incarnation(control, environment.uid, environment.pod_uid, credentials) as watch,
        ):
            # Establish the watch before quiescence. Opening a new watch binds
            # the incarnation and can wait for an in-progress seal.
            frames = aiter(watch)
            first_state = await anext(frames)
            assert first_state.environment_runtime_boot_id
            with history_service.process.paused():
                await environment.site.suspend(environment.uid)
                async for state in frames:
                    assert state.environment_uid == environment.uid
                    assert state.incarnation_uid == environment.pod_uid
                    assert state.environment_runtime_boot_id == first_state.environment_runtime_boot_id
                    assert state.facts.quiesce_stage != session_pb2.QUIESCE_STAGE_QUIESCED
                    if state.facts.quiesce_stage == session_pb2.QUIESCE_STAGE_FLUSHING:
                        break
                else:
                    raise AssertionError("Runtime observation ended before the seal was pending")
                pod = await client.CoreV1Api(environment.server.api).read_namespaced_pod(
                    environment.name, environment.namespace
                )
                assert pod.metadata.uid == environment.pod_uid
                assert pod.metadata.deletion_timestamp is None
                pending = await service.GetEnvironment(
                    pb.GetEnvironmentRequest(environment_uid=environment.uid), timeout=10
                )
                observed = pending.environment.observed_state
                assert observed.runtime_incarnation_uid == environment.pod_uid
                assert observed.stop_stage == "Quiescing"
                assert observed.quiesced_incarnation_uid != environment.pod_uid
                async with environment.policy_controller.client(ENVIRONMENT_CONTROLLER_URI) as policy:
                    registration = await policy.inspect_workload_registration(environment.registration_owner)
                    assert registration is not None
                    assert registration.requested_pod_uid == environment.pod_uid
                    assert registration.credential_id == environment.credential_id
        async for attempt in assertion_attempts(timeout=30, interval=0.1, reraise=True):
            with attempt:
                sealed = await history_service.reader.read_session_events(session_id, limit=1000)
                assert sealed.feed_state.HasField("sealed")
        assert sealed.feed_state.sealed.incarnation_uid == environment.pod_uid
        cursor = sealed.feed_state.sealed.cursor
        assert cursor == sealed.entries[-1].cursor > 0
        async for attempt in assertion_attempts(timeout=45, interval=0.2, reraise=True):
            with attempt:
                view = await service.GetEnvironment(
                    pb.GetEnvironmentRequest(environment_uid=environment.uid), timeout=10
                )
                assert view.environment.observed_state.stop_stage == "Stopped"
                assert view.environment.observed_state.quiesced_incarnation_uid == environment.pod_uid
                assert not (
                    await client.CoreV1Api(environment.server.api).list_namespaced_pod(environment.namespace)
                ).items

    assert await _claims(environment) == claims
    template = (
        await service.GetEnvironmentTemplate(
            pb.GetEnvironmentTemplateRequest(name=environment.site.template), timeout=10
        )
    ).template
    await service.UpdateEnvironmentTemplate(
        pb.UpdateEnvironmentTemplateRequest(name=template.name, uid=template.uid, spec=_template(legacy=False).spec),
        timeout=10,
    )
    resumed = await service.ResumeEnvironment(
        pb.ResumeEnvironmentRequest(
            environment_uid=environment.uid, resume_token=view.environment.actions.resume_token
        ),
        timeout=10,
    )
    assert resumed.outcome == pb.RESUME_OUTCOME_REQUESTED
    successor = await environment.replace_runner_pod()
    assert successor.pod_uid != environment.pod_uid
    assert await _claims(successor) == claims
    async with _runner(successor, gateway_service, config, ingress, storage, legacy=False) as (new, _):
        result = await asyncio.to_thread(
            new.container.get_wrapped_container().exec_run,
            ["sh", "-ec", "test ! -e /runtime; cat /workspace/project/marker"],
        )
        assert result.exit_code == 0, result.output
        assert result.output == b"kept\n", result.output
        second = await dispatcher.submit_input(session_id, str(uuid4()), "Recall the fruit")
        await admitted(dispatcher, second)
        request = await model.request()
        assert request.user_texts == ["Remember APRICOT", "Recall the fruit"]
        await model.reply(request, Text("APRICOT"))
        after = await recorded(history_service, session_id, cursor)
        assert after[0].event.journal_reopened.incarnation_uid == successor.pod_uid
        (started,) = events.of_kind(after, "harness_started")
        assert started.event.harness_started.resumed
        history = list((await history_service.reader.read_session_events(session_id, limit=1000)).entries)
        events.assert_contiguous(history)
        assert history[: len(sealed.entries)] == list(sealed.entries)
        completed = [entry.event.turn_completed.status for entry in events.of_kind(history, "turn_completed")]
        assert completed == [event_pb2.TURN_STATUS_COMPLETED] * 2
        assert (storage / claims[_RUNTIME] / "marker").read_text() == "retired\n"


if __name__ == "__main__":
    pytest_bazel.main()
