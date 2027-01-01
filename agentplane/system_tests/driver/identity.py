"""An Identity for a scenario that creates its Environment itself, granted as a launch grants it.

Scenarios create, read and delete Identities through PolicyService.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import aclosing, asynccontextmanager
from typing import TypedDict

import grpc
from google.rpc import error_details_pb2, status_pb2
from tenacity import AsyncRetrying, retry_if_exception, stop_after_delay, wait_fixed

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.grpc.calls import RefusedError
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import native_client
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.policy_service import policy_client, policy_manager_client

# gazelle:include_dep @pypi//protobuf

# Keep in sync with IdentityUIDLabel in agentplane/policy/client/resolution/records.go.
IDENTITY_UID_LABEL = "agentplane.allegedly.works/identity-uid"
# Environment claim synchronization runs every 60 s, including after the Kubernetes object is gone.
CLAIM_RELEASE_SECONDS = 75


# Preset-less launches use the self-session grant declared by the isolated fixture chart.
LAUNCH_DEFAULT_POLICY_SETS = ("test-self-sessions", "inference-experiments")


class ScenarioIdentity(TypedDict):
    namespace: str
    name: str
    uid: str


def identity_ref(identity: ScenarioIdentity) -> identity_pb2.Identity:
    """The exact Identity incarnation a Session names when it is created."""
    return identity_pb2.Identity(name=identity["name"], uid=identity["uid"])


async def get_identity(cluster: Cluster, name: str) -> identity_pb2.Identity:
    """The live incarnation of the Identity of this name, as PolicyService serves it."""
    async with policy_client(cluster) as client:
        identity = await client.get_identity(name)
    if identity is None:
        raise LookupError(f"Identity {name=} does not exist")
    return identity_pb2.Identity(name=name, uid=identity.identity.uid)


async def environment_identity(
    cluster: Cluster, environment: environment_service_pb2.EnvironmentDescriptor
) -> identity_pb2.Identity:
    """The live Identity incarnation a launched Environment's spec.identity binds."""
    if not environment.HasField("identity_uid"):
        raise ValueError(f"Environment {environment.name} binds no Identity")
    async with policy_client(cluster) as client:
        identity = await client.get_identity_by_uid(environment.identity_uid)
    if identity is None:
        raise LookupError(f"Identity {environment.identity_uid=} does not exist")
    return identity_pb2.Identity(name=identity.identity.name, uid=identity.identity.uid)


class ScenarioIdentityReferencedError(RuntimeError):
    """A fixture Identity still has an Environment, grant, or workload credential reference."""


async def create_scenario_identity(cluster: Cluster, name: str, policy_sets: list[str]) -> ScenarioIdentity:
    """Create one fixture Identity and its Identity-owned PolicySet grant, as a launch does."""
    async with policy_client(cluster) as client:
        record = await client.create_identity(name, f"System-test Identity {name}.")
        if policy_sets:
            await client.grant_identity_policy_binding(record, policy_sets)
    created = record.identity
    return {"namespace": created.namespace, "name": created.name, "uid": created.uid}


def _pending_claims(error: BaseException) -> set[tuple[str, str]]:
    cause = error.__cause__
    if not isinstance(error, RefusedError) or not isinstance(cause, grpc.aio.AioRpcError):
        return set()
    for key, value in cause.trailing_metadata() or ():
        if key != "grpc-status-details-bin" or not isinstance(value, bytes):
            continue
        for detail in status_pb2.Status.FromString(value).details:
            failure = error_details_pb2.PreconditionFailure()
            if detail.Unpack(failure):
                return {(violation.type, violation.subject) for violation in failure.violations}
    return set()


def _identity_has_pending_cleanup(error: BaseException) -> bool:
    claims = {kind for kind, _ in _pending_claims(error)}
    return bool(claims) and claims <= {"EnvironmentClaim", "SessionClaim", "ConnectionClaim", "WorkloadCredential"}


async def _close_detached_sessions(cluster: Cluster, identity: ScenarioIdentity, session_ids: list[str]) -> None:
    """A retained Session holds its own claim after the fixture Environment is gone."""
    async with native_client(cluster) as dispatcher:
        for session_id in session_ids:
            session = await dispatcher.get_session(session_id)
            if session.identity != identity_ref(identity) or not session.status.detached:
                continue
            if session.status.admission == session_dispatcher_pb2.SessionStatus.ADMISSION_OPEN:
                await dispatcher.unary(
                    dispatcher.stub.CloseSession, session_dispatcher_pb2.CloseSessionRequest(session_id=session_id)
                )


async def delete_scenario_identity(cluster: Cluster, identity: ScenarioIdentity) -> None:
    """Delete only an unreferenced fixture Identity incarnation that was created."""
    async with policy_client(cluster) as client:
        current = await client.get_identity(identity["name"])
        if current is None or current.identity.uid != identity["uid"]:
            return

        async with (
            native_environment_client(cluster) as environments,
            aclosing(environments.environment_snapshots()) as snapshots,
        ):
            inventory = await anext(snapshots)
        for environment in inventory:
            if environment.identity_uid == identity["uid"]:
                raise ScenarioIdentityReferencedError(f"Environment/{environment.name} references Identity")

        # Delete test-created bindings that still reference the Identity before deleting it.
        bindings = await client.bindings_for_identity(identity["uid"])
        foreign = [binding for binding in bindings if binding.labels.get(IDENTITY_UID_LABEL) != identity["uid"]]
        if foreign:
            async with policy_manager_client(cluster) as manager:
                for binding in foreign:
                    await manager.delete_policy_binding(record_uid=binding.identity.uid)

        # Claims and runner WorkloadCredentials can outlive the Environment briefly. Let PolicyService
        # keep refusing the UID-fenced delete until those references have cleared.
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(CLAIM_RELEASE_SECONDS),
            wait=wait_fixed(1),
            retry=retry_if_exception(_identity_has_pending_cleanup),
            reraise=True,
        ):
            with attempt:
                try:
                    await client.delete_identity(current)
                except RefusedError as error:
                    session_ids = [key for kind, key in _pending_claims(error) if kind == "SessionClaim"]
                    if session_ids:
                        await _close_detached_sessions(cluster, identity, session_ids)
                    raise


@asynccontextmanager
async def scenario_identity(cluster: Cluster, name: str, policy_sets: list[str]) -> AsyncIterator[ScenarioIdentity]:
    """Yield the exact Identity for Environment and Session creation with its launch policy grant.

    Delete the Identity after the scenario so garbage collection removes its binding.
    """
    identity = await create_scenario_identity(cluster, name, policy_sets)
    try:
        yield identity
    finally:
        await delete_scenario_identity(cluster, identity)
