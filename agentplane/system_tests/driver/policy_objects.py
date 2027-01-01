"""Own PolicyService records created by a system-test case."""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from types import TracebackType
from typing import Any, Literal
from uuid import uuid4

from more_itertools import one
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.policy.api import policy_service_pb2
from agentplane.system_tests.driver.cleanup import finish_cleanup
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_service import policy_manager_client
from agentplane.system_tests.driver.tracing import tracer

# Allow the Action Service to reconnect and publish a complete effective-policy snapshot.
POLICY_SYNC_SECONDS = 120.0

type PolicyKind = Literal["set", "binding", "credential"]


class PolicyObjectNotReadyError(Exception):
    """The Action Service has not yet resolved the expected binding and sets."""


@dataclass
class _CreatedPolicy:
    kind: PolicyKind
    name: str
    key: str = field(default_factory=lambda: str(uuid4()))
    uid: str | None = None


@dataclass
class PolicyObjects:
    """PolicyService records removed when the scope ends."""

    cluster: Cluster
    created: list[_CreatedPolicy] = field(default_factory=list)

    async def __aenter__(self) -> PolicyObjects:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> bool:
        del traceback
        with tracer.start_as_current_span("system_test.mcp.policy_cleanup"):
            (await finish_cleanup(self._delete_all())).propagate(exc, note="Policy resource cleanup also failed")
        return False

    async def _create(self, kind: PolicyKind, name: str, spec: dict[str, Any]) -> str:
        owned = _CreatedPolicy(kind, name)
        async with policy_manager_client(self.cluster) as manager:
            self.created.append(owned)
            created: (
                policy_service_pb2.PolicySet | policy_service_pb2.PolicyBinding | policy_service_pb2.EgressCredential
            )
            match kind:
                case "set":
                    created = await manager.create_policy_set(name, spec, idempotency_key=owned.key)
                case "binding":
                    created = await manager.create_policy_binding(name, spec, idempotency_key=owned.key)
                case "credential":
                    created = await manager.create_egress_credential(name, spec, idempotency_key=owned.key)
            owned.uid = created.identity.uid
        return created.identity.uid

    async def create_set(self, name: str, grants: list[dict[str, Any]]) -> str:
        return await self._create("set", name, {"grants": grants})

    async def create_egress_credential(self, name: str, spec: dict[str, Any]) -> str:
        return await self._create("credential", name, spec)

    async def create_policy_set(self, name: str, auto_approve: list[dict[str, Any]]) -> str:
        return await self.create_set(name, [{"autoApprove": policy} for policy in auto_approve])

    async def create_binding(
        self, name: str, *, environment: environment_service_pb2.EnvironmentDescriptor, policy_set_uids: list[str]
    ) -> str:
        return await self.create_identity_binding(
            name, identity_uid=environment.identity_uid, policy_set_uids=policy_set_uids
        )

    async def delete_binding(self, name: str) -> None:
        """Withdraw a binding this scope created; its later cleanup tolerates the absence."""
        uid = one(owned.uid for owned in self.created if owned.kind == "binding" and owned.name == name)
        assert uid is not None
        async with policy_manager_client(self.cluster) as manager:
            await manager.delete_policy_binding(record_uid=uid)

    async def create_identity_binding(self, name: str, *, identity_uid: str, policy_set_uids: list[str]) -> str:
        spec: dict[str, Any] = {
            "subject": {"identity": {"uid": identity_uid}},
            "policySetRefs": [{"uid": uid} for uid in policy_set_uids],
        }
        await self._create("binding", name, spec)
        return name

    async def get_policy_set(self, name: str) -> policy_service_pb2.PolicySet:
        async with policy_manager_client(self.cluster) as manager:
            found = await manager.get_policy_set(name)
        if found is None:
            raise LookupError(f"PolicySet/{name} is missing")
        return found

    async def bind(
        self, environment: environment_service_pb2.EnvironmentDescriptor, name: str, auto_approve: list[dict[str, Any]]
    ) -> tuple[str, str]:
        """Create and bind an Action policy set to `environment`'s Identity."""
        suffix = uuid4().hex[:8]
        set_name = f"systest-{name}-{suffix}"
        set_uid = await self.create_policy_set(set_name, auto_approve)
        binding_name = await self.create_binding(
            f"{environment.name}-{name}-{suffix}", environment=environment, policy_set_uids=[set_uid]
        )
        return set_name, binding_name

    async def wait_ready(self, name: str, condition_type: str) -> None:
        """Wait until the named condition is True for the binding's current generation."""
        with tracer.start_as_current_span("system_test.policy_ready"):
            async with policy_manager_client(self.cluster) as manager:
                await manager.wait_for_binding(name, condition_type, timeout_s=POLICY_SYNC_SECONDS, poll_s=1)

    async def wait_for_effective_policy(
        self,
        read_policy: Callable[[], Awaitable[action_service_pb2.CallerActionPolicy]],
        *,
        identity_name: str,
        binding_sets: dict[str, set[str]],
    ) -> None:
        """Wait until the Action Service's current view resolves each expected binding and PolicySet."""
        with tracer.start_as_current_span("system_test.effective_action_policy"):
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(POLICY_SYNC_SECONDS),
                wait=wait_fixed(1),
                retry=retry_if_exception_type(PolicyObjectNotReadyError),
                reraise=True,
            ):
                with attempt:
                    policy = await read_policy()
                    if not policy.synced:
                        raise PolicyObjectNotReadyError(f"Identity {identity_name}: Action policy is not synced")
                    if policy.identity.name != identity_name:
                        raise AssertionError(
                            f"Action policy identity is {policy.identity.name!r}, expected {identity_name!r}"
                        )
                    resolved = {
                        binding.name: {policy_set.name for policy_set in binding.policy_sets}
                        for binding in policy.bindings
                    }
                    for name, expected_sets in binding_sets.items():
                        if name not in resolved or not expected_sets <= resolved[name]:
                            raise PolicyObjectNotReadyError(
                                f"Identity {identity_name}: PolicyBinding/{name} has resolved sets "
                                f"{sorted(resolved.get(name, set()))}, expected {sorted(expected_sets)}"
                            )

    async def _delete_all(self) -> None:
        if not self.created:
            return
        failures: list[BaseException] = []
        async with policy_manager_client(self.cluster) as manager:
            for owned in reversed(self.created):
                try:
                    uid = owned.uid
                    if uid is None:
                        record: (
                            policy_service_pb2.PolicySet
                            | policy_service_pb2.PolicyBinding
                            | policy_service_pb2.EgressCredential
                            | None
                        )
                        match owned.kind:
                            case "set":
                                record = await manager.get_policy_set(owned.name, create_idempotency_key=owned.key)
                            case "binding":
                                record = await manager.get_policy_binding(owned.name, create_idempotency_key=owned.key)
                            case "credential":
                                record = await manager.get_egress_credential(
                                    owned.name, create_idempotency_key=owned.key
                                )
                        if record is None:
                            continue
                        uid = record.identity.uid
                    match owned.kind:
                        case "set":
                            await manager.delete_policy_set(record_uid=uid)
                        case "binding":
                            await manager.delete_policy_binding(record_uid=uid)
                        case "credential":
                            await manager.delete_egress_credential(record_uid=uid)
                except BaseException as error:
                    failures.append(error)
        if failures:
            raise BaseExceptionGroup("Policy resource cleanup failed", failures)
