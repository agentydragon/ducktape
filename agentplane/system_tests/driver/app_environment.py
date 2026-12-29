"""App-backed Environment readiness, lifecycle operations, and cleanup diagnostics."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncIterator, Callable, Coroutine
from contextlib import AsyncExitStack, aclosing, asynccontextmanager
from datetime import datetime
from types import TracebackType
from typing import Any, Literal

# gazelle:include_dep @pypi//protobuf
import httpx
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from opentelemetry import trace
from tenacity import AsyncRetrying, retry_if_exception, stop_after_attempt, wait_fixed

from agentplane.app.testing.client import Client
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.crd_group import GROUP
from agentplane.environment_labels import ENVIRONMENT_UID_LABEL
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import (
    ENVIRONMENT_READY_SECONDS,
    ENVIRONMENT_RUNTIME_CONTAINER,
    POD_TEMPLATE,
    Environments,
)
from agentplane.system_tests.driver.environment_ownership import release_owned_environments, remember_environment
from agentplane.system_tests.driver.identity import (
    LAUNCH_DEFAULT_POLICY_SETS,
    ScenarioIdentity,
    create_scenario_identity,
    delete_scenario_identity,
)
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.runtime_kind import RunnerCredentialKind, runner_credential_kind
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.vm import boot_rcu
from agentplane.system_tests.vm.launcher_topology import assert_admitted_launcher_topology
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


@asynccontextmanager
async def environment_scope(
    cluster: Cluster, client: Client, phase_tracer: trace.Tracer
) -> AsyncIterator[Environments]:
    """Own every Environment created in this scope, including one that never becomes ready."""
    async with AsyncExitStack() as cleanup:
        owned: list[identity_pb2.EnvironmentTarget] = []
        failed_vm_readiness: dict[
            str, tuple[environment_service_pb2.EnvironmentDescriptor, EnvironmentNotReadyError]
        ] = {}

        async def release_owned(
            _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
        ) -> bool:
            if not owned:
                return False

            async def release_one(target: identity_pb2.EnvironmentTarget) -> None:
                failed_readiness = failed_vm_readiness.get(target.uid)
                if failed_readiness is not None:
                    view, readiness_error = failed_readiness
                    try:
                        path = boot_rcu.capture_readiness_failure(
                            view, undeclared_outputs_dir() / "vm-artifacts", namespace=cluster.namespace
                        )
                        readiness_error.add_note(f"Passive host QEMU readiness snapshot: {path}")
                    except Exception as diagnostic_error:
                        readiness_error.add_note(f"Passive host QEMU readiness snapshot failed: {diagnostic_error!r}")
                await suspend_and_delete(cluster, client, target.name, target.uid)

            if isinstance(exc, asyncio.CancelledError):
                try:
                    await release_owned_environments(owned, release_one)
                except BaseException as cleanup_error:
                    if cleanup_error is not exc:
                        raise exc from cleanup_error
                    raise
            else:
                await cleanup_without_masking(exc, lambda: release_owned_environments(owned, release_one))
            return False

        launched_identities: list[ScenarioIdentity] = []

        async def delete_launched_identities(
            _exc_type: type[BaseException] | None, exc: BaseException | None, _traceback: TracebackType | None
        ) -> bool:
            cleanup_errors: list[Exception] = []
            for identity in reversed(launched_identities):
                try:
                    await delete_scenario_identity(cluster, identity)
                except Exception as cleanup_error:
                    if exc is None:
                        cleanup_errors.append(cleanup_error)
                    else:
                        exc.add_note(f"Scenario Identity cleanup also failed ({type(cleanup_error).__name__}).")
            if cleanup_errors:
                if len(cleanup_errors) == 1:
                    raise cleanup_errors[0]
                raise ExceptionGroup("Scenario Identity cleanup failed", cleanup_errors)
            return False

        # Run after every Environment is released so its WorkloadCredential no longer references the
        # Identity. Deletion uses the exact Identity UID and retries while controller-owned refs clear.
        cleanup.push_async_exit(delete_launched_identities)
        cleanup.push_async_exit(release_owned)

        async def create(
            name: str,
            *,
            template: str | None = None,
            spec: environment_service_pb2.EnvironmentSpec | None = None,
            policies: list[str] | None = None,
            preset: str | None = None,
            idle_suspend_after_seconds: int | None = None,
        ) -> environment_service_pb2.EnvironmentDescriptor:
            if template is None:
                template = "" if spec is not None else POD_TEMPLATE
            with phase_tracer.start_as_current_span(
                "system_test.environment.create",
                attributes={"environment.name": name, "environment.template": template},
            ):
                request = environment_service_pb2.CreateEnvironmentRequest(name=name, template=template, spec=spec)
                if preset is not None:
                    request.preset = preset
                if idle_suspend_after_seconds is not None:
                    request.idle_suspend_after.seconds = idle_suspend_after_seconds
                # The baseline sets a preset grants, beside the scenario's own: these launches use no preset.
                sets = sorted({*LAUNCH_DEFAULT_POLICY_SETS, *(policies or [])})
                identity = await create_scenario_identity(cluster, name, sets)
                request.acting_identity_uid = identity["uid"]
                try:
                    created = await client.create_environment(request)
                except httpx.HTTPStatusError as error:
                    # A definite refusal means no Environment references this Identity. Timeouts and
                    # throttling may hide an accepted create, so leave the Identity for recovery.
                    status = error.response.status_code
                    if 400 <= status < 500 and status not in (408, 429):
                        await delete_scenario_identity(cluster, identity)
                    raise
                launched_identities.append(identity)
            # Register the exact acknowledged incarnation before any follow-on watch or Get can fail.
            remember_environment(owned, created)
            try:
                view = await wait_until_running(client, created)
            except EnvironmentNotReadyError as error:
                failed_view = error.last_view
                try:
                    path = await _write_environment_diagnostics(
                        cluster,
                        client,
                        created.name,
                        created.uid,
                        [failed_view] if failed_view is not None else None,
                        stage="readiness",
                    )
                    error.add_note(f"Environment readiness diagnostics: {path}")
                except Exception as diagnostic_error:
                    error.add_note(f"Environment readiness diagnostics failed: {diagnostic_error!r}")
                if (
                    failed_view is not None
                    and failed_view.name == created.name
                    and failed_view.uid == created.uid
                    and runner_credential_kind(failed_view) is RunnerCredentialKind.VM
                ):
                    failed_vm_readiness[created.uid] = (failed_view, error)
                raise
            kind = runner_credential_kind(view)
            if kind is None:
                raise EnvironmentNotReadyError(
                    f"Environment {view.name} ({view.uid}) reached Ready without a runner credential binding",
                    last_view=view,
                )
            if kind is RunnerCredentialKind.VM:
                if not view.kubernetes_diagnostics.HasField("pod"):
                    raise EnvironmentNotReadyError(
                        f"VM Environment {view.name} ({view.uid}) reached Ready without a launcher Pod identity",
                        last_view=view,
                    )
                await assert_admitted_launcher_topology(cluster, view.name, view.uid, view.kubernetes_diagnostics.pod)
            return view

        yield create


def record_launch_transitions(span: trace.Span, view: environment_service_pb2.EnvironmentDescriptor) -> None:
    """Mark controller and kubelet launch steps before the watch consumer observes Ready."""
    pod_status = (
        MessageToDict(view.kubernetes_diagnostics.pod.status)
        if view.kubernetes_diagnostics.HasField("pod") and view.kubernetes_diagnostics.pod.HasField("status")
        else None
    )
    for fact in view.observed_state.conditions:
        if fact.status == "True" and fact.HasField("last_transition_time"):
            span.add_event(f"environment.{fact.type}", timestamp=fact.last_transition_time.ToNanoseconds())
    for condition in _dicts((pod_status or {}).get("conditions")):
        at = condition.get("lastTransitionTime")
        if condition.get("status") == "True" and isinstance(at, str):
            span.add_event(f"pod.{condition.get('type')}", timestamp=_nanoseconds(at))
    for container in _dicts((pod_status or {}).get("containerStatuses")):
        state = container.get("state")
        running = state.get("running") if isinstance(state, dict) else None
        started = running.get("startedAt") if isinstance(running, dict) else None
        if isinstance(started, str):
            span.add_event(
                "pod.container_started", {"container": str(container.get("name"))}, timestamp=_nanoseconds(started)
            )


def _dicts(value: object) -> list[dict[str, object]]:
    return [item for item in value if isinstance(item, dict)] if isinstance(value, list) else []


def _nanoseconds(timestamp: str) -> int:
    return int(datetime.fromisoformat(timestamp).timestamp() * 1e9)


class EnvironmentNotReadyError(Exception):
    """A lifecycle wait ended before the expected Environment state was observed."""

    def __init__(self, message: str, *, last_view: environment_service_pb2.EnvironmentDescriptor | None = None) -> None:
        super().__init__(message)
        self.last_view = last_view


async def wait_until_running(client: Client, target: EnvironmentRef) -> environment_service_pb2.EnvironmentDescriptor:
    """Wait for the named Environment incarnation to report its own Ready condition."""
    if not target.name or not target.uid:
        raise ValueError("an Environment name and UID are required")
    name, expected_uid = target.name, target.uid
    with tracer.start_as_current_span(
        "system_test.environment.ready", attributes={"environment.name": name, "environment.uid": expected_uid}
    ) as ready_span:
        deadline = asyncio.timeout(ENVIRONMENT_READY_SECONDS)
        last_status: dict[str, object] | None = None
        last_view: environment_service_pb2.EnvironmentDescriptor | None = None
        try:
            async with deadline, aclosing(client.environment_snapshots()) as snapshots:
                async for snapshot in snapshots:
                    candidates = [row for row in snapshot if row.name == name]
                    observed = next((row for row in candidates if row.uid == expected_uid), None)
                    if observed is None:
                        if candidates:
                            raise EnvironmentNotReadyError(
                                f"{name} has been replaced: expected {expected_uid}, "
                                f"observed {', '.join(row.uid for row in candidates)}",
                                last_view=last_view,
                            )
                        continue
                    view = observed
                    last_view = view
                    last_status = MessageToDict(view.observed_state)
                    if (
                        view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
                        and view.observed_state.HasField("readiness")
                        and view.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_READY
                    ):
                        record_launch_transitions(ready_span, view)
                        return view
                raise EnvironmentNotReadyError(
                    f"{name}'s Environment inventory stream ended before observing Ready", last_view=last_view
                )
        except TimeoutError as error:
            if not deadline.expired():
                raise
            raise EnvironmentNotReadyError(
                f"{name} did not reach Ready within {ENVIRONMENT_READY_SECONDS}s: {last_status}", last_view=last_view
            ) from error


async def suspend_and_delete(cluster: Cluster, client: Client, name: str, uid: str) -> None:
    with tracer.start_as_current_span(
        "system_test.environment.cleanup", attributes={"environment.name": name, "environment.uid": uid}
    ) as cleanup:
        target = identity_pb2.EnvironmentTarget(name=name, uid=uid)
        # Suspend sets running=false on the exact UID, even if a prior call lost its reply.
        async for attempt in AsyncRetrying(
            retry=retry_if_exception(lambda e: isinstance(e, httpx.HTTPStatusError) and e.response.status_code == 503),
            stop=stop_after_attempt(3),
            wait=wait_fixed(1),
            reraise=True,
        ):
            with attempt:
                await client.suspend_environment(target)
        cleanup.add_event("suspend.accepted")
        # Deletion admission reads effective mode, which the controller publishes after the spec write.
        delete_requested = False
        last_snapshot = None
        try:
            async with (
                asyncio.timeout(ENVIRONMENT_READY_SECONDS),
                aclosing(client.environment_snapshots()) as snapshots,
            ):
                async for snapshot in snapshots:
                    last_snapshot = snapshot
                    view = next((view for view in snapshot if view.name == name), None)
                    if view is None:
                        if delete_requested:
                            # A removed watch item may also mean the caller lost visibility. Verify
                            # the controller has removed this exact incarnation's record before reusing its name.
                            await _wait_for_environment_deletion(cluster, name, uid)
                            cleanup.add_event("deleted")
                            return
                        continue
                    if view.uid != uid:
                        raise EnvironmentNotReadyError(f"{name} has been replaced: expected {uid}, observed {view.uid}")
                    # Quiesce checks the Environment resource version before contacting the Runtime.
                    # Deletion during that call changes the version and can cost a full retry interval.
                    if (
                        not delete_requested
                        and view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
                        and view.observed_state.stop_stage != "Quiescing"
                    ):
                        cleanup.add_event("suspended")
                        await client.delete_environment(target)
                        cleanup.add_event("delete.accepted")
                        # The delete response only accepts the request. Keep controllers and kubelet alive
                        # until the finalizer has removed the VM/Pod and released its volumes.
                        delete_requested = True
                raise EnvironmentNotReadyError(f"{name}'s stream ended before observing deletion")
        except TimeoutError as error:
            try:
                path = await _write_environment_diagnostics(cluster, client, name, uid, last_snapshot, stage="cleanup")
                error.add_note(f"Environment cleanup diagnostics: {path}")
            except Exception as diagnostic_error:
                error.add_note(f"Environment cleanup diagnostics failed: {diagnostic_error!r}")
            raise


async def _wait_for_environment_deletion(cluster: Cluster, name: str, uid: str) -> None:
    async with native_environment_client(cluster) as environment:
        while True:
            view = await environment.find_environment(name)
            if view is None:
                return
            if view.uid != uid:
                raise EnvironmentNotReadyError(f"{name} has been replaced: expected {uid}, observed {view.uid}")
            await asyncio.sleep(0.25)


async def _write_environment_diagnostics(
    cluster: Cluster, client: Client, name: str, uid: str, last_snapshot: Any, *, stage: Literal["readiness", "cleanup"]
) -> str:
    """Capture failed lifecycle evidence before suspension removes the workload."""

    diagnostic: dict[str, Any] = {
        "environment_name": name,
        "environment_uid": uid,
        "last_live_snapshot": None if last_snapshot is None else [MessageToDict(row) for row in last_snapshot],
    }

    async def app_state(key: str, operation: Callable[[], Coroutine[Any, Any, Message]]) -> None:
        try:
            async with asyncio.timeout(10):
                value = await operation()
                diagnostic[key] = MessageToDict(
                    value, preserving_proto_field_name=True, always_print_fields_with_no_presence=True
                )
        except Exception as error:
            diagnostic[f"{key}_error"] = repr(error)

    observed = next((row for row in last_snapshot or [] if row.name == name and row.uid == uid), None)
    state_operations = [
        app_state(
            "runtime_diagnostics",
            lambda: client.runtime_diagnostics(identity_pb2.EnvironmentTarget(name=name, uid=uid)),
        )
    ]
    if observed is not None:
        state_operations.append(app_state("app_environment", lambda: client.get_environment(observed)))
    await asyncio.gather(*state_operations)

    async def kubectl(*args: str) -> dict[str, Any]:
        try:
            return {"returncode": 0, "stdout": await cluster.kubectl(*args, timeout_s=10)}
        except Exception as error:
            return {"error": repr(error)}

    async def current_environment() -> dict[str, Any]:
        try:
            async with asyncio.timeout(10), native_environment_client(cluster) as environment:
                view = await environment.find_environment(name)
                return {"environment": MessageToDict(view) if view is not None else None}
        except Exception as error:
            return {"error": repr(error)}

    resource, pods, controller_logs, gateway_logs = await asyncio.gather(
        current_environment(),
        kubectl("get", "pods", "-l", f"{GROUP}/sandbox={name}", "-o", "json"),
        kubectl("logs", "deployment/sessions", "--all-pods=true", "--tail=100", "--since=10m"),
        kubectl("logs", "deployment/sessions", "--all-pods=true", "--tail=100", "--since=10m"),
    )
    diagnostic["environment_service"] = resource
    diagnostic["environment_pods"] = pods
    diagnostic["environment_controller_logs"] = controller_logs
    diagnostic["runner_gateway_logs"] = gateway_logs
    if pods.get("returncode") == 0:
        owned = [
            pod
            for pod in json.loads(pods["stdout"])["items"]
            if pod["metadata"].get("labels", {}).get(ENVIRONMENT_UID_LABEL) == uid
            and any(container["name"] == ENVIRONMENT_RUNTIME_CONTAINER for container in pod["spec"]["containers"])
        ]

        async def runtime_logs(pod: dict[str, Any]) -> dict[str, Any]:
            pod_name = pod["metadata"]["name"]
            current, previous = await asyncio.gather(
                kubectl("logs", f"pod/{pod_name}", "-c", ENVIRONMENT_RUNTIME_CONTAINER, "--tail=100", "--since=10m"),
                kubectl("logs", f"pod/{pod_name}", "-c", ENVIRONMENT_RUNTIME_CONTAINER, "--previous", "--tail=100"),
            )
            after = await kubectl("get", "pod", pod_name, "-o", "json")
            if after.get("returncode") != 0 or json.loads(after["stdout"])["metadata"]["uid"] != pod["metadata"]["uid"]:
                return {
                    "pod_name": pod_name,
                    "pod_uid": pod["metadata"]["uid"],
                    "status_before": pod.get("status"),
                    "identity_unverified": True,
                    "pod_after": after,
                }
            return {
                "pod_name": pod_name,
                "pod_uid": pod["metadata"]["uid"],
                "status_before": pod.get("status"),
                "current": current,
                "previous": previous,
                "pod_after": after,
            }

        diagnostic["environment_runtime_logs"] = await asyncio.gather(*(runtime_logs(pod) for pod in owned))
    path = undeclared_outputs_dir() / f"environment-{stage}-{name}.json"
    path.write_text(json.dumps(diagnostic, indent=2) + "\n")
    return str(path)
