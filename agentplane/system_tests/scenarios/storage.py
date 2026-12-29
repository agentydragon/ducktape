"""Storage fixtures with separate templates, identities and claims. File probes use no model turns."""

from __future__ import annotations

import asyncio
import base64
import copy
import json
import shlex
from collections.abc import Callable
from contextlib import AbstractContextManager, AsyncExitStack, aclosing
from dataclasses import dataclass
from functools import partial
from uuid import uuid4

import pytest
from google.protobuf.json_format import MessageToDict
from kubernetes_asyncio import client as k8s
from opentelemetry.trace import Span

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.env import config_pb2
from agentplane.environment_labels import ENVIRONMENT_UID_LABEL
from agentplane.grpc.calls import RefusedError, ServiceError
from agentplane.proto import identity_pb2, session_pb2, volume_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient, is_stopped
from agentplane.system_tests.driver.executor import Executor
from agentplane.system_tests.driver.identity import LAUNCH_DEFAULT_POLICY_SETS, identity_ref, scenario_identity
from agentplane.system_tests.driver.native_platform import (
    NativePlatformClients,
    native_environment_client,
    native_platform_clients,
    template_writer_client,
)
from agentplane.system_tests.driver.session import run_session_setup_script
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.driver.workload_registrations import live_registration
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf

BOUND_SECONDS = 300
DELETE_SECONDS = 120
RECORD = "agentplane.allegedly.works/workspace-record"
# The template's workspace claim mount, also Runtime's workspace root.
WORKSPACE_DIR = "/state/workspaces"
# Runtime requires a child of its workspace root; the mount root itself is forbidden.
CWD = f"{WORKSPACE_DIR}/storage-systest-cwd"


@dataclass(frozen=True)
class VmStorage:
    storage_class: str
    check_boot: Callable[[], None]


def _stage(label: str, *, case: str, name: str) -> AbstractContextManager[Span]:
    return tracer.start_as_current_span(
        f"system_test.storage.{label}", attributes={"storage.case": case, "environment.name": name}
    )


async def _ready_controller(cluster: Cluster, *, case: str) -> dict:
    """Wait for the storage precondition and retain startup failures before Environment creation."""
    evidence: dict = {}
    try:
        with tracer.start_as_current_span("system_test.storage.controller_ready", attributes={"storage.case": case}):
            # Deployment availability during stack setup is a past observation: the
            # controller may restart before the case begins. A CI restart
            # recovered in 11s; bound this precondition independently of storage work.
            controller = json.loads(
                await cluster.kubectl(
                    "wait",
                    "deployment/sessions",
                    "--for=jsonpath={.status.readyReplicas}=1",
                    "--timeout=30s",
                    "-o",
                    "json",
                    timeout_s=40,
                )
            )
        assert isinstance(controller, dict)
        assert controller["status"].get("readyReplicas") == 1
        evidence["deployment"] = controller
        return controller
    finally:
        # Recovery must not erase the controller crash. Capture previous stderr
        # even on success; these artifacts stay private, like other fixture logs.
        try:
            async with asyncio.timeout(15):
                deployment = await cluster.get_object("deployment", "sessions")
                evidence.setdefault("deployment", deployment)
                selector = ",".join(
                    f"{key}={value}" for key, value in deployment["spec"]["selector"]["matchLabels"].items()
                )
                pods = json.loads(await cluster.kubectl("get", "pods", f"--selector={selector}", "-o", "json"))["items"]
                evidence["pods"] = pods
                for pod in pods:
                    for status in pod.get("status", {}).get("containerStatuses", []):
                        if not status.get("restartCount"):
                            continue
                        key = f"{pod['metadata']['name']}/{status['name']}"
                        try:
                            logs = await cluster.kubectl(
                                "logs",
                                pod["metadata"]["name"],
                                "-c",
                                status["name"],
                                "--previous",
                                "--tail=200",
                                timeout_s=10,
                            )
                        except Exception as error:
                            logs = f"read_error: {error}"
                        evidence.setdefault("previous_logs", {})[key] = logs
        except Exception as error:
            evidence["diagnostic_error"] = str(error)
        (undeclared_outputs_dir() / f"storage-{case}-controller-startup.json").write_text(
            json.dumps(evidence, indent=2) + "\n"
        )


async def _condition(
    environment: EnvironmentServiceClient,
    target: identity_pb2.EnvironmentTarget,
    condition: str,
    *,
    check_boot: Callable[[], None] | None,
) -> None:
    def holds(view: environment_service_pb2.EnvironmentDescriptor) -> bool:
        return any(entry.type == condition and entry.status == "True" for entry in view.observed_state.conditions)

    async with asyncio.TaskGroup() as tasks:
        waiting = tasks.create_task(environment.wait_for_environment(target, holds, timeout_s=BOUND_SECONDS))
        if check_boot is not None and condition == "Ready":
            while not waiting.done():
                check_boot()
                await asyncio.wait([waiting], timeout=0.25)


async def _incarnation(environment: EnvironmentServiceClient, target: identity_pb2.EnvironmentTarget) -> dict:
    state = (await environment.get_environment(target)).observed_state
    assert state.runtime_incarnation_name
    assert state.runtime_incarnation_uid
    return {"name": state.runtime_incarnation_name, "uid": state.runtime_incarnation_uid}


async def _readiness_snapshot(
    cluster: Cluster, environment: EnvironmentServiceClient, target: identity_pb2.EnvironmentTarget
) -> dict:
    """Capture readiness before fixture cleanup removes the workload."""
    name = target.name
    snapshot: dict = {}
    try:
        view = await environment.get_environment(target)
        state = view.observed_state
        snapshot["environment"] = {
            "uid": view.uid,
            "conditions": [MessageToDict(condition) for condition in state.conditions],
            "incarnation": {"name": state.runtime_incarnation_name, "uid": state.runtime_incarnation_uid}
            if state.runtime_incarnation_uid
            else None,
        }
    except Exception as error:
        snapshot["environment"] = {"read_error": str(error)}
    for kind in ("virtualmachine", "virtualmachineinstance"):
        try:
            obj = await cluster.get_object(kind, name)
        except Exception as error:
            snapshot[kind] = {"read_error": str(error)}
        else:
            status = obj.get("status", {})
            snapshot[kind] = {
                "uid": obj["metadata"]["uid"],
                "phase": status.get("phase"),
                "run_strategy": obj.get("spec", {}).get("runStrategy"),
                "conditions": status.get("conditions", []),
                "reason": status.get("reason"),
                "message": status.get("message"),
            }

    pods = json.loads(
        await cluster.kubectl("get", "pods", "--selector=agentplane.allegedly.works/sandbox=" + name, "-o", "json")
    )["items"]
    pod_names = {pod["metadata"]["name"] for pod in pods}
    snapshot["pods"] = [
        {
            "name": pod["metadata"]["name"],
            "uid": pod["metadata"]["uid"],
            "node": pod.get("spec", {}).get("nodeName"),
            "phase": pod.get("status", {}).get("phase"),
            "conditions": pod.get("status", {}).get("conditions", []),
            "containers": [
                {
                    "name": status["name"],
                    "ready": status.get("ready"),
                    "started": status.get("started"),
                    "restart_count": status.get("restartCount"),
                    "state": next(iter(status.get("state", {})), None),
                    "last_state": next(iter(status.get("lastState", {})), None),
                }
                for status in pod.get("status", {}).get("containerStatuses", [])
            ],
        }
        for pod in pods
    ]
    for pod, pod_snapshot in zip(pods, snapshot["pods"], strict=True):
        for status in pod.get("status", {}).get("containerStatuses", []):
            if "terminated" not in status.get("lastState", {}):
                continue
            try:
                logs = await cluster.kubectl(
                    "logs", pod["metadata"]["name"], "-c", status["name"], "--previous", "--tail=100"
                )
            except Exception as error:
                logs = f"read_error: {error}"
            pod_snapshot.setdefault("previous_logs", {})[status["name"]] = logs
    events = json.loads(await cluster.kubectl("get", "events", "-o", "json"))["items"]
    snapshot["events"] = [
        {key: event.get(key) for key in ("eventTime", "firstTimestamp", "lastTimestamp", "type", "reason", "message")}
        | {"object": event.get("involvedObject", {}).get("name"), "kind": event.get("involvedObject", {}).get("kind")}
        for event in events
        if event.get("involvedObject", {}).get("name") in ({name} | pod_names)
    ]
    return snapshot


async def _delete(cluster: Cluster, plural: str, name: str, uid: str, *, group: str, version: str) -> None:
    async with cluster.api_client() as api:
        await k8s.CustomObjectsApi(api).delete_namespaced_custom_object(
            group,
            version,
            cluster.namespace,
            plural,
            name,
            body=k8s.V1DeleteOptions(preconditions=k8s.V1Preconditions(uid=uid)),
        )
    await cluster.kubectl("wait", f"{plural}.{group}/{name}", "--for=delete", "--timeout=120s")


async def _suspend(environment: EnvironmentServiceClient, target: identity_pb2.EnvironmentTarget) -> None:
    await environment.suspend_environment(target)
    await environment.wait_for_environment(target, is_stopped, timeout_s=BOUND_SECONDS)


async def _cleanup(
    cluster: Cluster,
    environment: EnvironmentServiceClient,
    target: identity_pb2.EnvironmentTarget,
    claims: list[str],
    *,
    case: str,
) -> None:
    stage = partial(_stage, case=case, name=target.name)
    errors: list[Exception] = []
    try:
        with stage("cleanup_suspend"):
            await _suspend(environment, target)
    except Exception as error:
        errors.append(error)
    # Delete is still attempted when suspension failed. It follows the controller's ordinary
    # seal policy; the fixture never removes a finalizer or forces shared state.
    try:
        with stage("cleanup_delete_environment"):
            await environment.delete_environment(target)
            await environment.wait_for_environment_removal(target, timeout_s=DELETE_SECONDS)
        with stage("cleanup_delete_claims"):
            for claim in claims:
                await cluster.kubectl("wait", f"pvc/{claim}", "--for=delete", "--timeout=120s")
    except Exception as error:
        errors.append(error)
    if errors:
        raise ExceptionGroup("storage fixture cleanup failed", errors)


async def _volumes(
    cluster: Cluster, environment: EnvironmentServiceClient, target: identity_pb2.EnvironmentTarget
) -> dict:
    name, uid = target.name, target.uid
    state = await cluster.get_object("pvc", f"{name}-state")
    assert not await cluster.kubectl("get", "pvc", f"{name}-runtime", "--ignore-not-found", "-o", "name")
    workspace = await cluster.get_object("pvc", f"{name}-workspace")
    assert state["status"]["phase"] == workspace["status"]["phase"] == "Bound"
    assert state["metadata"]["labels"][ENVIRONMENT_UID_LABEL] == uid
    record = workspace["metadata"].get("annotations", {}).get(RECORD)
    assert workspace["metadata"]["labels"][ENVIRONMENT_UID_LABEL] == uid
    assert record is not None
    binding = (await environment.get_environment(target)).observed_state.workspace_binding
    assert binding.name == workspace["metadata"]["name"]
    assert binding.uid == workspace["metadata"]["uid"]
    layout = {"type": binding.layout_type}
    if binding.filesystem:
        layout["filesystem"] = binding.filesystem
    assert layout == json.loads(record)["layout"]
    return {
        "state": {
            "name": state["metadata"]["name"],
            "uid": state["metadata"]["uid"],
            "pv": state["spec"]["volumeName"],
            "storage_class": state["spec"]["storageClassName"],
            "volume_mode": state["spec"].get("volumeMode", "Filesystem"),
        },
        "workspace": {
            "name": workspace["metadata"]["name"],
            "uid": workspace["metadata"]["uid"],
            "pv": workspace["spec"]["volumeName"],
            "storage_class": workspace["spec"]["storageClassName"],
            "volume_mode": workspace["spec"].get("volumeMode", "Filesystem"),
            "record": record,
        },
    }


async def _probe(
    platform: NativePlatformClients,
    name: str,
    environment_uid: str,
    identity: identity_pb2.Identity,
    marker: str,
    *,
    vm: bool,
    initialize: bool = False,
) -> dict:
    state = "/state/storage-systest-state"
    workspace = f"{WORKSPACE_DIR}/storage-systest-workspace"
    source = "set -eu\n"
    if initialize:
        source += f"echo {shlex.quote(marker)} > {state}\necho {shlex.quote(marker)} > {workspace}\nsync\n"
    source += f'test "$(cat {state})" = {shlex.quote(marker)}\nsha256sum {state}\n'
    source += f'test "$(cat {workspace})" = {shlex.quote(marker)}\nsha256sum {workspace}\n'
    if not vm:
        # The Pod image declares awk/coreutils, but not util-linux's findmnt.
        source += f"awk '$5 == \"{WORKSPACE_DIR}\" {{ print; found=1 }} END {{ exit !found }}' /proc/self/mountinfo\n"
    else:
        source += f"findmnt -n -o FSTYPE,SOURCE,TARGET -T {WORKSPACE_DIR}\n"
        home_marker = "/state/home/storage-systest-home"
        if initialize:
            source += f"echo {shlex.quote(marker)} > {home_marker}\nsync\n"
        source += 'test "$HOME" = /state/home\ntest "$(stat -c \'%u:%g\' "$HOME")" = 107:107\n'
        source += 'test "$(stat -c \'%a\' "$HOME")" = 700\n'
        source += f'test "$(cat {home_marker})" = {shlex.quote(marker)}\nsha256sum {home_marker}\n'
    source += "printf 'STORAGE_PROBE_OK\\n'\n"
    session = uuid4()
    stdout, _ = await run_session_setup_script(
        platform.dispatcher,
        platform.history,
        environment_uid=environment_uid,
        identity=identity,
        session_id=session,
        harness=session_pb2.HARNESS_CODEX,
        model="chatgpt-sub/oai-responses/gpt-6-luna",
        cwd=CWD,
        setup_script=source,
    )
    assert "STORAGE_PROBE_OK" in stdout
    return {"session": str(session), "stdout": stdout, "setup_exit_code": 0}


@dataclass(frozen=True)
class StorageStack:
    cluster: Cluster
    controller_image: str
    vm_storage: VmStorage | None
    case: str


async def prepare_storage(cluster: Cluster, *, vm_storage: VmStorage | None = None) -> StorageStack:
    """Wait for the controller before querying it, then check isolation once per storage batch."""
    case = "vm-raw" if vm_storage is not None else "pod-directory"
    controller = await _ready_controller(cluster, case=case)
    async with (
        asyncio.timeout(30),
        native_environment_client(cluster) as environment,
        aclosing(environment.environment_snapshots()) as snapshots,
    ):
        assert not await anext(snapshots), "storage scenarios require a stack with no other Environment users"
    return StorageStack(cluster, controller["spec"]["template"]["spec"]["containers"][0]["image"], vm_storage, case)


async def fresh_workspace_storage_survives_replacement(storage: StorageStack, executor: Executor) -> None:
    cluster = storage.cluster
    vm_storage = storage.vm_storage
    vm = vm_storage is not None
    check_boot = vm_storage.check_boot if vm_storage is not None else None
    case = storage.case
    async with template_writer_client(cluster) as templates:
        base = MessageToDict(await templates.get_template(executor.template))
    name = f"systest-storage-{case}-{uuid4().hex[:8]}"
    stage = partial(_stage, case=case, name=name)
    template = name
    spec = copy.deepcopy(base["spec"])
    marker = f"storage-test-{uuid4().hex}"
    policies = list(LAUNCH_DEFAULT_POLICY_SETS)
    evidence: dict = {
        "case": case,
        "namespace": cluster.namespace,
        "controller_image": storage.controller_image,
        "base_template": base,
        "environment": name,
        "passed": False,
        "cleanup_complete": False,
    }
    path = undeclared_outputs_dir() / f"storage-{case}.json"

    def save() -> None:
        path.write_text(json.dumps(evidence, indent=2) + "\n")

    save()
    async with (
        native_platform_clients(cluster) as platform,
        template_writer_client(cluster) as templates,
        AsyncExitStack() as stack,
    ):
        with stage("create_template"):
            created_template = await templates.create_template(template, spec)

        async def delete_template() -> None:
            with stage("delete_template"):
                await templates.delete_template(created_template)

        stack.push_async_callback(delete_template)
        identity = await stack.enter_async_context(scenario_identity(cluster, name, policies))
        environment = platform.environment
        with stage("create_environment"):
            target = await environment.create_environment(
                environment_service_pb2.CreateEnvironmentRequest(
                    name=name, template=template, acting_identity_uid=identity["uid"]
                )
            )
        uid = target.uid
        environment_uid = uid
        evidence["environment_uid"] = uid

        async def cleanup_environment() -> None:
            with stage("cleanup_environment"):
                await _cleanup(
                    cluster, environment, target, [f"{name}-{claim}" for claim in ("state", "workspace")], case=case
                )

        stack.push_async_callback(cleanup_environment)
        save()
        try:
            with stage("ready"):
                await _condition(environment, target, "Ready", check_boot=check_boot)
        except Exception as error:
            evidence["readiness_error"] = str(error)
            try:
                evidence["readiness_snapshot"] = await _readiness_snapshot(cluster, environment, target)
            except Exception as diagnostic_error:
                evidence["readiness_snapshot_error"] = str(diagnostic_error)
            try:
                evidence["environment_controller_logs"] = await cluster.kubectl(
                    "logs",
                    "deployment/sessions",
                    "--all-pods=true",
                    "--all-containers=true",
                    "--tail=200",
                    "--since=10m",
                )
            except Exception as diagnostic_error:
                evidence["environment_controller_logs_error"] = str(diagnostic_error)
            save()
            raise
        old_incarnation = await _incarnation(environment, target)
        before = await _volumes(cluster, environment, target)
        if vm:
            workspace_pv = await cluster.get_object("pv", before["workspace"]["pv"])
            assert before["state"]["storage_class"] == "local-path"
            assert before["state"]["volume_mode"] == "Filesystem"
            assert vm_storage is not None
            assert before["workspace"]["storage_class"] == vm_storage.storage_class
            assert before["workspace"]["volume_mode"] == workspace_pv["spec"]["volumeMode"] == "Block"
            assert workspace_pv["spec"]["local"]["path"].startswith("/dev/loop")
            assert json.loads(before["workspace"]["record"])["layout"] == {
                "type": "BlockFilesystem",
                "filesystem": "ext4",
            }
            evidence["raw_block_pv"] = {
                "name": workspace_pv["metadata"]["name"],
                "path": workspace_pv["spec"]["local"]["path"],
                "capacity": workspace_pv["spec"]["capacity"]["storage"],
                "volume_mode": workspace_pv["spec"]["volumeMode"],
            }
        workload = await cluster.get_object("virtualmachine" if vm else "pod", name)
        workload_uid = workload["metadata"]["uid"]
        workload_spec = workload["spec"]["template"]["spec"] if vm else workload["spec"]
        attachment = next(volume for volume in workload_spec["volumes"] if volume["name"] == "workspace")
        assert attachment["persistentVolumeClaim"]["claimName"] == before["workspace"]["name"]
        evidence.update(
            before=before,
            old_incarnation=old_incarnation,
            workspace_attachment=attachment,
            original_workload_uid=workload_uid,
        )
        with stage("first_probe"):
            evidence["first_probe"] = await _probe(
                platform, name, environment_uid, identity_ref(identity), marker, vm=vm, initialize=True
            )
        if vm:
            assert "\next4 " in evidence["first_probe"]["stdout"]
        save()
        with stage("first_suspend"):
            await _suspend(environment, target)
        with stage("first_workload_delete"):
            await cluster.kubectl("wait", f"pod/{old_incarnation['name']}", "--for=delete", "--timeout=120s")
        # Ordinary VM suspension halts the VM and removes its VMI/launcher, retaining the VM and
        # all its disks. VM-object replacement is a separate explicit fixture operation below.
        if vm:
            await cluster.kubectl("wait", f"virtualmachineinstance/{name}", "--for=delete", "--timeout=120s")
        with stage("retained_volumes_after_suspend"):
            assert await _volumes(cluster, environment, target) == before
        with stage("resume_request"):
            await environment.resume_environment(target)
        with stage("resumed_ready"):
            await _condition(environment, target, "Ready", check_boot=check_boot)
        new_incarnation = await _incarnation(environment, target)
        assert new_incarnation["uid"] != old_incarnation["uid"]
        with stage("retained_volumes_after_resume"):
            after = await _volumes(cluster, environment, target)
            assert after["state"] == before["state"]
            assert after == before
        if vm:
            assert (await cluster.get_object("virtualmachine", name))["metadata"]["uid"] == workload_uid
        evidence.update(after=after, new_incarnation=new_incarnation)
        with stage("resumed_probe"):
            evidence["resumed_probe"] = await _probe(
                platform, name, environment_uid, identity_ref(identity), marker, vm=vm
            )
        save()
        if vm:
            await _suspend(environment, target)
            await cluster.kubectl("wait", f"pod/{new_incarnation['name']}", "--for=delete", "--timeout=120s")
            await cluster.kubectl("wait", f"virtualmachineinstance/{name}", "--for=delete", "--timeout=120s")
            halted = await cluster.get_object("virtualmachine", name)
            assert halted["metadata"]["uid"] == workload_uid
            assert halted["spec"]["runStrategy"] == "Halted"
            assert halted["metadata"]["labels"][ENVIRONMENT_UID_LABEL] == uid
            # Delete only this recorded, fully stopped fixture VM. The Environment-owned workspace
            # claim survives replacement of its VM.
            await _delete(cluster, "virtualmachines", name, workload_uid, group="kubevirt.io", version="v1")
            assert await _volumes(cluster, environment, target) == before
            await environment.resume_environment(target)
            await _condition(environment, target, "Ready", check_boot=check_boot)
            replacement = await cluster.get_object("virtualmachine", name)
            assert replacement["metadata"]["uid"] != workload_uid
            replacement_incarnation = await _incarnation(environment, target)
            assert replacement_incarnation["uid"] != new_incarnation["uid"]
            replacement_volumes = await _volumes(cluster, environment, target)
            assert replacement_volumes["state"] == before["state"]
            assert replacement_volumes == before
            evidence["replacement"] = {
                "workload_uid": replacement["metadata"]["uid"],
                "incarnation": replacement_incarnation,
                "volumes": replacement_volumes,
                "probe": await _probe(platform, name, environment_uid, identity_ref(identity), marker, vm=vm),
            }
        evidence["passed"] = True
        save()
    evidence["cleanup_complete"] = True
    save()


async def _check_managed_launch(
    cluster: Cluster,
    target: identity_pb2.EnvironmentTarget,
    store: environment_service_pb2.Volume,
    workspace: environment_service_pb2.Volume,
) -> None:
    """Check the retained claims and the mounted launch against this Pod's accepted credential."""
    pod = await cluster.get_object("pod", target.name)
    spec = pod["spec"]
    runner = next(c for c in spec["containers"] if c["name"] == ENVIRONMENT_RUNTIME_CONTAINER)
    mounts = {m["mountPath"]: m["name"] for m in runner["volumeMounts"]}
    claims = {
        v["name"]: v["persistentVolumeClaim"]["claimName"] for v in spec["volumes"] if "persistentVolumeClaim" in v
    }
    assert claims == {
        mounts["/state"]: store.kubernetes.claim_name,
        mounts[WORKSPACE_DIR]: workspace.kubernetes.claim_name,
    }

    encoded = await cluster.exec(
        target.name,
        "sh",
        "-ec",
        """
        cd /run/agentplane/sandbox
        test ! -e launch.json.harness-store-uid
        base64 launch.pb
        """,
        container=ENVIRONMENT_RUNTIME_CONTAINER,
    )
    launch = config_pb2.Launch.FromString(base64.b64decode(encoded))
    registration = await live_registration(cluster, target.name)
    assert registration.accepted_incarnation == ("pod", pod["metadata"]["uid"])
    assert launch.sandbox.control_uri == registration.uri
    assert launch.sandbox.name == target.name
    assert launch.sandbox.uid == target.uid
    assert launch.harness_store_uid == store.uid


async def retained_volumes_survive_environment_deletion(storage: StorageStack, template: str) -> None:
    cluster = storage.cluster
    name = f"systest-retained-{uuid4().hex[:8]}"
    marker = uuid4().hex
    async with (
        native_platform_clients(cluster) as platform,
        template_writer_client(cluster) as templates,
        AsyncExitStack() as stack,
    ):
        environment = platform.environment
        spec = MessageToDict(await templates.get_template(template))["spec"]
        created = await templates.create_template(name, spec)
        stack.push_async_callback(templates.delete_template, created)
        identity = await stack.enter_async_context(scenario_identity(cluster, name, list(LAUNCH_DEFAULT_POLICY_SETS)))
        # Exercise two real class names on the fixture's single local-path provisioner.
        base = await cluster.get_object("storageclass", "local-path")
        await cluster.kubectl(
            "create",
            "-f",
            "-",
            body={
                "apiVersion": "storage.k8s.io/v1",
                "kind": "StorageClass",
                "metadata": {"name": name},
                "provisioner": base["provisioner"],
                "volumeBindingMode": base["volumeBindingMode"],
                "parameters": base.get("parameters", {}),
            },
        )
        stack.push_async_callback(cluster.kubectl, "delete", "storageclass", name)

        async def delete_volume(uid: str) -> None:
            async with asyncio.timeout(DELETE_SECONDS):
                while True:
                    try:
                        await environment.unary(
                            environment.stub.DeleteVolume, environment_service_pb2.DeleteVolumeRequest(uid=uid)
                        )
                        return
                    except ServiceError as error:
                        if error.code.name != "UNAVAILABLE":
                            raise
                        await asyncio.sleep(1)

        async def allocate(purpose: volume_pb2.VolumePurpose, storage_class: str) -> environment_service_pb2.Volume:
            request = environment_service_pb2.CreateVolumeRequest(
                uid=str(uuid4()),
                purpose=purpose,
                layout=volume_pb2.VOLUME_LAYOUT_DIRECTORY_TREE,
                pool_uid=await environment.create_storage_pool(storage_class),
                capacity_bytes=10 << 30,
            )
            created: environment_service_pb2.CreateVolumeResponse = await environment.unary(
                environment.stub.CreateVolume, request
            )
            volume = created.volume
            assert volume.uid == request.uid
            assert volume.purpose == request.purpose
            assert volume.layout == request.layout
            assert volume.pool_uid == request.pool_uid
            assert volume.capacity_bytes == request.capacity_bytes
            assert volume.kubernetes.claim_uid
            return volume

        state = await allocate(volume_pb2.VOLUME_PURPOSE_HARNESS_STORE, "local-path")
        workspace = await allocate(volume_pb2.VOLUME_PURPOSE_WORKSPACE, name)
        stack.push_async_callback(delete_volume, workspace.uid)

        async def check_reservation(uid: str) -> None:
            for volume in (state, workspace):
                read: environment_service_pb2.GetVolumeResponse = await environment.unary(
                    environment.stub.GetVolume, environment_service_pb2.GetVolumeRequest(uid=volume.uid)
                )
                observed = read.volume
                assert observed.uid == volume.uid
                assert observed.purpose == volume.purpose
                assert observed.layout == volume.layout
                assert observed.pool_uid == volume.pool_uid
                assert observed.capacity_bytes == volume.capacity_bytes
                assert observed.environment_uid == uid
                assert observed.kubernetes.claim_uid == volume.kubernetes.claim_uid
                pvc = await cluster.get_object("pvc", volume.kubernetes.claim_name)
                assert pvc["metadata"]["uid"] == volume.kubernetes.claim_uid
                assert pvc["spec"]["storageClassName"] == volume.kubernetes.storage_class

        first_uid = ""
        launches = {
            "original": environment_service_pb2.CreateEnvironmentRequest(
                template=name, harness_store_uid=state.uid, workspace_volume_uid=workspace.uid
            ),
            # The Volumes outlive the template: an Environment that names none takes them over.
            "replacement": environment_service_pb2.CreateEnvironmentRequest(
                spec=environment_service_pb2.EnvironmentSpec(
                    workspace=environment_service_pb2.WorkspaceSource(volume_uid=workspace.uid),
                    harness_store_uid=state.uid,
                    kubernetes_pod=environment_service_pb2.KubernetesPod(
                        resources=environment_service_pb2.KubernetesResourceRequirements(
                            requests=environment_service_pb2.KubernetesResources(cpu="250m", memory="128Mi"),
                            limits=environment_service_pb2.KubernetesResources(cpu="2", memory="1Gi"),
                        )
                    ),
                )
            ),
        }
        for suffix, request in launches.items():
            request.name = f"{name}-{suffix}"
            request.acting_identity_uid = identity["uid"]
            target = await environment.create_environment(request)
            try:
                assert target.uid != first_uid
                first_uid = target.uid
                await _condition(environment, target, "Ready", check_boot=None)
                await check_reservation(target.uid)
                await _check_managed_launch(cluster, target, state, workspace)
                if suffix == "original":
                    old_pod = await _incarnation(environment, target)
                    await _suspend(environment, target)
                    await cluster.kubectl("wait", f"pod/{target.name}", "--for=delete", "--timeout=120s")
                    await environment.resume_environment(target)
                    await _condition(environment, target, "Ready", check_boot=None)
                    assert (await _incarnation(environment, target))["uid"] != old_pod["uid"]
                    await check_reservation(target.uid)
                    await _check_managed_launch(cluster, target, state, workspace)
                await _probe(
                    platform,
                    target.name,
                    target.uid,
                    identity_ref(identity),
                    marker,
                    vm=False,
                    initialize=suffix == "original",
                )
            finally:
                await _cleanup(cluster, environment, target, [], case="retained")
            await check_reservation("")

        # The probes created durable Sessions. Even detached Sessions must keep their HarnessStore.
        with pytest.raises(RefusedError, match="a retained Session requires this HarnessStore"):
            await delete_volume(state.uid)
        await check_reservation("")
