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
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls.config import SANDBOX_CONTROLLER_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import event_pb2, session_pb2, volume_pb2
from agentplane.sandbox_resource import SANDBOX_LABEL, SANDBOX_UID_LABEL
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
async def sandbox(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[EnvironmentCluster]:
    async with environment_cluster(api_server, policy_controllers, template=_template(legacy=True)) as box:
        await client.CoreV1Api(api_server.api).create_namespaced_persistent_volume_claim(
            box.namespace,
            client.V1PersistentVolumeClaim(
                metadata=client.V1ObjectMeta(
                    name=_RUNTIME, labels={SANDBOX_LABEL: box.name, SANDBOX_UID_LABEL: box.uid}
                ),
                spec=client.V1PersistentVolumeClaimSpec(
                    access_modes=["ReadWriteOnce"],
                    resources=client.V1VolumeResourceRequirements(requests={"storage": "1Gi"}),
                ),
            ),
        )
        yield box


async def _claims(box: EnvironmentCluster) -> dict[str, str]:
    claims = await client.CoreV1Api(box.server.api).list_namespaced_persistent_volume_claim(box.namespace)
    assert all(not pvc.metadata.deletion_timestamp for pvc in claims.items)
    return {pvc.metadata.name: pvc.metadata.uid for pvc in claims.items}


async def _retained_mounts(box: EnvironmentCluster, claims: dict[str, str]) -> dict[str, str]:
    response = await box.site.service.ListVolumes(pb.ListVolumesRequest(), timeout=10)
    assert not response.next_after_uid
    paths = {volume_pb2.VOLUME_PURPOSE_HARNESS_STORE: "/state", volume_pb2.VOLUME_PURPOSE_WORKSPACE: "/workspace"}
    mounts = {}
    for volume in response.volumes:
        if volume.environment_uid == box.uid:
            backing = volume.kubernetes
            assert claims[backing.claim_name] == backing.claim_uid
            mounts[paths[volume.purpose]] = backing.claim_name
    assert set(mounts) == set(paths.values())
    return mounts


@asynccontextmanager
async def _runner(
    box: EnvironmentCluster,
    gateway: DispatcherProcess,
    config: RunnerTestConfig,
    ingress: config_pb2.Endpoint,
    storage: Path,
    *,
    legacy: bool,
) -> AsyncIterator[tuple[RunnerProcess, config_pb2.EnvironmentRuntimeControl]]:
    # envtest has no kubelet. Back each actual Pod mount with a directory
    # selected by the API server's PVC UID, never by a reusable claim name.
    pod = await client.CoreV1Api(box.server.api).read_namespaced_pod(box.name, box.namespace)
    assert pod.metadata.uid == box.pod_uid
    claims = await _claims(box)
    volumes = {v.name: v.persistent_volume_claim.claim_name for v in pod.spec.volumes if v.persistent_volume_claim}
    mounts = {m.mount_path: volumes[m.name] for m in pod.spec.containers[0].volume_mounts if m.name in volumes}
    expected = await _retained_mounts(box, claims)
    if legacy:
        expected["/runtime"] = _RUNTIME
    assert mounts == expected
    assert set(volumes.values()) == set(expected.values())
    control = runtime_control(gateway, box, config.state_dir.parent)
    async with model_config() as endpoint:
        # Each Pod gets its own control credential, including after resume.
        command = launches.command(
            replace(config, launch=replace(config.launch, sandbox=box.identity)),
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
            credentials = gateway.environment_service.channel_credentials(SANDBOX_CONTROLLER_URI)
            await bind_incarnation(control, box.uid, box.pod_uid, credentials)
            await gateway.environment_service.wait_for_runner(gateway.environment_runtime_client(), box)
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
    sandbox: EnvironmentCluster,
    gateway_service: DispatcherProcess,
    dispatcher: SessionDispatcherClient,
    history_service: GoHistoryService,
    model: ScriptedModel,
    config: RunnerTestConfig,
    ingress: config_pb2.Endpoint,
    tmp_path_factory: pytest.TempPathFactory,
) -> None:
    storage = tmp_path_factory.mktemp("claims")
    claims = await _claims(sandbox)
    retained = await _retained_mounts(sandbox, claims)
    assert set(claims) == {*retained.values(), _RUNTIME}
    service = sandbox.site.service
    async with _runner(sandbox, gateway_service, config, ingress, storage, legacy=True) as (old, control):
        spec = launches.spec(session_pb2.HARNESS_CLAUDE, Path("/workspace/project"), sandbox.identity)
        session_id = await create_and_wait(dispatcher, spec, sandbox.execution_identity)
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
        credentials = gateway_service.environment_service.channel_credentials(SANDBOX_CONTROLLER_URI)
        async with (
            asyncio.timeout(30),
            observe_incarnation(control, sandbox.uid, sandbox.pod_uid, credentials) as watch,
        ):
            # Establish the watch before quiescence. Opening a new watch binds
            # the incarnation and can wait for an in-progress seal.
            frames = aiter(watch)
            first_state = await anext(frames)
            assert first_state.environment_runtime_boot_id
            with history_service.process.paused():
                await sandbox.site.suspend(sandbox.uid)
                async for state in frames:
                    assert state.environment_uid == sandbox.uid
                    assert state.incarnation_uid == sandbox.pod_uid
                    assert state.environment_runtime_boot_id == first_state.environment_runtime_boot_id
                    assert state.facts.quiesce_stage != session_pb2.QUIESCE_STAGE_QUIESCED
                    if state.facts.quiesce_stage == session_pb2.QUIESCE_STAGE_FLUSHING:
                        break
                else:
                    raise AssertionError("Runtime observation ended before the seal was pending")
                pod = await client.CoreV1Api(sandbox.server.api).read_namespaced_pod(sandbox.name, sandbox.namespace)
                assert pod.metadata.uid == sandbox.pod_uid
                assert pod.metadata.deletion_timestamp is None
                pending = await service.GetEnvironment(
                    pb.GetEnvironmentRequest(environment_uid=sandbox.uid), timeout=10
                )
                observed = pending.environment.observed_state
                assert observed.runtime_incarnation_uid == sandbox.pod_uid
                assert observed.stop_stage == "Quiescing"
                assert observed.quiesced_incarnation_uid != sandbox.pod_uid
                async with sandbox.policy_controller.client(SANDBOX_CONTROLLER_URI) as policy:
                    registration = await policy.inspect_workload_registration(sandbox.registration_owner)
                    assert registration is not None
                    assert registration.requested_pod_uid == sandbox.pod_uid
                    assert registration.credential_id == sandbox.credential_id
        async for attempt in assertion_attempts(timeout=30, interval=0.1, reraise=True):
            with attempt:
                sealed = await history_service.reader.read_session_events(session_id, limit=1000)
                assert sealed.feed_state.HasField("sealed")
        assert sealed.feed_state.sealed.incarnation_uid == sandbox.pod_uid
        cursor = sealed.feed_state.sealed.cursor
        assert cursor == sealed.entries[-1].cursor > 0
        async for attempt in assertion_attempts(timeout=45, interval=0.2, reraise=True):
            with attempt:
                view = await service.GetEnvironment(pb.GetEnvironmentRequest(environment_uid=sandbox.uid), timeout=10)
                assert view.environment.observed_state.stop_stage == "Stopped"
                assert view.environment.observed_state.quiesced_incarnation_uid == sandbox.pod_uid
                assert not (await client.CoreV1Api(sandbox.server.api).list_namespaced_pod(sandbox.namespace)).items

    assert await _claims(sandbox) == claims
    template = (
        await service.GetEnvironmentTemplate(pb.GetEnvironmentTemplateRequest(name=sandbox.site.template), timeout=10)
    ).template
    await service.UpdateEnvironmentTemplate(
        pb.UpdateEnvironmentTemplateRequest(name=template.name, uid=template.uid, spec=_template(legacy=False).spec),
        timeout=10,
    )
    resumed = await service.ResumeEnvironment(
        pb.ResumeEnvironmentRequest(environment_uid=sandbox.uid, resume_token=view.environment.actions.resume_token),
        timeout=10,
    )
    assert resumed.outcome == pb.RESUME_OUTCOME_REQUESTED
    successor = await sandbox.replace_runner_pod()
    assert successor.pod_uid != sandbox.pod_uid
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
