"""An Identity for a scenario that writes its Sandbox object directly, granted as a launch grants it.

Identities are created, read and deleted through PolicyService, so the scenarios hold for either `identity_store`.
"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import TypedDict

from agentplane.crd_group import GROUP
from agentplane.environments.v1 import environment_service_pb2
from agentplane.policy_sets import POLICY_BINDINGS_PLURAL
from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_service import policy_client

# gazelle:include_dep @pypi//protobuf

API_VERSION = f"{GROUP}/v1alpha1"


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


async def delete_scenario_identity(cluster: Cluster, identity: ScenarioIdentity) -> None:
    """Delete only an unreferenced fixture Identity incarnation that was created."""
    async with policy_client(cluster) as client:
        current = await client.get_identity(identity["name"])
        if current is None or current.identity.uid != identity["uid"]:
            return

        namespace = f"--namespace={identity['namespace']}"
        sandboxes = json.loads(await cluster.kubectl("get", "sandboxes", namespace, "-o", "json"))["items"]
        for sandbox in sandboxes:
            if sandbox.get("spec", {}).get("identity", {}).get("name") == identity["name"]:
                raise ScenarioIdentityReferencedError(
                    f"Sandbox/{sandbox['metadata']['namespace']}/{sandbox['metadata']['name']} references Identity"
                )

        # DeleteIdentity refuses while a PolicyBinding the Identity does not own names it. A scenario's own
        # `PolicyObjects` bindings are such, and their scope can outlive the Sandbox that ends this Identity.
        bindings = json.loads(await cluster.kubectl("get", POLICY_BINDINGS_PLURAL, namespace, "-o", "json"))["items"]
        for binding in bindings:
            owners = binding["metadata"].get("ownerReferences", [])
            if binding["spec"]["subject"].get("identity", {}).get("name") == identity["name"] and not any(
                owner["uid"] == identity["uid"] for owner in owners
            ):
                await cluster.kubectl(
                    "delete", POLICY_BINDINGS_PLURAL, binding["metadata"]["name"], namespace, "--ignore-not-found"
                )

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
