"""An Identity for a scenario that creates its Sandbox itself, granted as a launch grants it.

Scenarios create, read and delete Identities through PolicyService.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import aclosing, asynccontextmanager
from typing import TypedDict

import grpc
from google.rpc import error_details_pb2, status_pb2
from tenacity import AsyncRetrying, retry_if_exception, stop_after_delay, wait_fixed

from agentplane.crd_group import GROUP
from agentplane.environments.v1 import environment_service_pb2
from agentplane.grpc.calls import RefusedError
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_platform import native_environment_client
from agentplane.system_tests.driver.policy_service import policy_client, policy_manager_client

# gazelle:include_dep @pypi//protobuf

API_VERSION = f"{GROUP}/v1alpha1"
# Sandbox claim synchronization runs every 60 s, including after the Kubernetes object is gone.
CLAIM_RELEASE_SECONDS = 75


# These preset-less launches grant the Identity-compatible baseline. Standing ServiceAccount
# callers retain the projected-token route in `basic`. Kept literal so the driver does not import cdk8s.
LAUNCH_DEFAULT_POLICY_SETS = ("basic-identity", "inference-experiments")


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


async def sandbox_identity(
    cluster: Cluster, sandbox: environment_service_pb2.EnvironmentDescriptor
) -> identity_pb2.Identity:
    """The live incarnation of the Identity a launched Sandbox's spec.identity names."""
    if not sandbox.identity_name:
        raise ValueError(f"Sandbox {sandbox.target.name} names no Identity")
    return await get_identity(cluster, sandbox.identity_name)


class ScenarioIdentityReferencedError(RuntimeError):
    """A fixture Identity still has a Sandbox, grant, or workload credential reference."""


async def create_scenario_identity(cluster: Cluster, name: str, policy_sets: list[str]) -> ScenarioIdentity:
    """Create one fixture Identity and its Identity-owned PolicySet grant, as a launch does."""
    async with policy_client(cluster) as client:
        record = await client.create_identity(name, f"System-test Identity {name}.")
        if policy_sets:
            await client.grant_identity_policy_binding(record, policy_sets)
    created = record.identity
    return {"namespace": created.namespace, "name": created.name, "uid": created.uid}


def _identity_has_pending_cleanup(error: BaseException) -> bool:
    cause = error.__cause__
    if not isinstance(error, RefusedError) or not isinstance(cause, grpc.aio.AioRpcError):
        return False
    for key, value in cause.trailing_metadata() or ():
        if key != "grpc-status-details-bin" or not isinstance(value, bytes):
            continue
        for detail in status_pb2.Status.FromString(value).details:
            failure = error_details_pb2.PreconditionFailure()
            if detail.Unpack(failure):
                return bool(failure.violations) and all(
                    violation.type in {"SandboxClaim", "SessionClaim", "ConnectionClaim", "WorkloadCredential"}
                    for violation in failure.violations
                )
    return False


async def delete_scenario_identity(cluster: Cluster, identity: ScenarioIdentity) -> None:
    """Delete only an unreferenced fixture Identity incarnation that was created."""
    async with policy_client(cluster) as client:
        current = await client.get_identity(identity["name"])
        if current is None or current.identity.uid != identity["uid"]:
            return

        async with (
            native_environment_client(cluster) as environment,
            aclosing(environment.environment_snapshots()) as snapshots,
        ):
            inventory = await anext(snapshots)
        for sandbox in inventory:
            if sandbox.identity_name == identity["name"]:
                raise ScenarioIdentityReferencedError(
                    f"Sandbox/{sandbox.target.namespace}/{sandbox.target.name} references Identity"
                )

        # Delete test-created bindings that still reference the Identity before deleting it.
        bindings = await client.bindings_for_identity(identity["name"])
        foreign = [
            binding
            for binding in bindings
            if not any(owner.uid == identity["uid"] for owner in binding.owner_references)
        ]
        if foreign:
            async with policy_manager_client(cluster) as manager:
                for binding in foreign:
                    await manager.delete_policy_binding(binding.identity.name, record_uid=binding.identity.uid)

        # Claims and runner WorkloadCredentials can outlive the Sandbox briefly. Let PolicyService
        # keep refusing the UID-fenced delete until those references have cleared.
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(CLAIM_RELEASE_SECONDS),
            wait=wait_fixed(1),
            retry=retry_if_exception(_identity_has_pending_cleanup),
            reraise=True,
        ):
            with attempt:
                await client.delete_identity(current)


@asynccontextmanager
async def scenario_identity(cluster: Cluster, name: str, policy_sets: list[str]) -> AsyncIterator[ScenarioIdentity]:
    """Create the Identity of this name and one binding of policy_sets that it owns, as a launch
    does (PolicyService GrantIdentityPolicyBinding); yield it (name for a Sandbox's spec.identity,
    name and UID for a Session); delete it, and by garbage collection its binding, once the scenario
    is done with it."""
    identity = await create_scenario_identity(cluster, name, policy_sets)
    try:
        yield identity
    finally:
        await delete_scenario_identity(cluster, identity)
