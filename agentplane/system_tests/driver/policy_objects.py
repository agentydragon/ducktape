"""Own PolicyService records created by a system-test case."""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from types import TracebackType
from typing import Any, Literal
from uuid import uuid4

from google.protobuf.json_format import MessageToDict
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.action_service.policies.resources import ACTION_RULE_TYPE
from agentplane.environments.v1 import environment_service_pb2
from agentplane.policy.v1 import policy_service_pb2
from agentplane.system_tests.driver.cleanup import finish_cleanup
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_service import policy_client, policy_manager_client
from agentplane.system_tests.driver.tracing import tracer

# Allow the Action Service to reconnect and publish a complete effective-policy snapshot.
POLICY_SYNC_SECONDS = 120.0

type PolicyKind = Literal["set", "binding", "credential", "account"]


class PolicyObjectNotReadyError(Exception):
    """The Action Service has not yet resolved the expected binding and sets."""


class PolicyBindingPresentError(Exception):
    """The binding, or the Action Service's view of it, is still there."""


def policy_sync_attempts(pending: type[PolicyObjectNotReadyError] | type[PolicyBindingPresentError]) -> AsyncRetrying:
    """Retry only the condition the caller is waiting for. Surface RPC failures immediately."""
    return AsyncRetrying(
        stop=stop_after_delay(POLICY_SYNC_SECONDS),
        wait=wait_fixed(1),
        retry=retry_if_exception_type(pending),
        reraise=True,
    )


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
                policy_service_pb2.PolicySet
                | policy_service_pb2.PolicyBinding
                | policy_service_pb2.EgressCredential
                | policy_service_pb2.ManagedServiceAccount
            )
            match kind:
                case "set":
                    created = await manager.create_policy_set(name, spec, idempotency_key=owned.key)
                case "binding":
                    created = await manager.create_policy_binding(name, spec, idempotency_key=owned.key)
                case "credential":
                    created = await manager.create_egress_credential(name, spec, idempotency_key=owned.key)
                case "account":
                    created = await manager.create_managed_service_account(name, spec, idempotency_key=owned.key)
            owned.uid = created.identity.uid
        return name

    async def create_set(self, name: str, rules: list[dict[str, Any]]) -> str:
        return await self._create("set", name, {"rules": rules})

    async def create_egress_credential(self, name: str, spec: dict[str, Any]) -> str:
        return await self._create("credential", name, spec)

    async def create_managed_service_account(self, name: str) -> str:
        return await self._create("account", name, {})

    async def create_policy_set(self, name: str, auto_approve: list[dict[str, Any]]) -> str:
        return await self.create_set(name, [{"type": ACTION_RULE_TYPE, "policy": policy} for policy in auto_approve])

    async def create_binding(
        self, name: str, *, sandbox: environment_service_pb2.EnvironmentDescriptor, policy_sets: list[str]
    ) -> str:
        return await self.create_identity_binding(name, identity_name=sandbox.identity_name, policy_sets=policy_sets)

    async def create_identity_binding(self, name: str, *, identity_name: str, policy_sets: list[str]) -> str:
        subject = {"identity": {"name": identity_name}}
        return await self._create(
            "binding", name, {"subject": subject, "policySetRefs": [{"name": policy} for policy in policy_sets]}
        )

    async def revoke_binding(self, name: str) -> None:
        uid = next(
            (owned.uid for owned in reversed(self.created) if owned.kind == "binding" and owned.name == name), None
        )
        async with policy_manager_client(self.cluster) as manager:
            await manager.delete_policy_binding(name, record_uid=uid)

    async def get_policy_set(self, name: str) -> policy_service_pb2.PolicySet:
        async with policy_manager_client(self.cluster) as manager:
            found = await manager.get_policy_set(name)
        if found is None:
            raise LookupError(f"PolicySet/{name} is missing")
        return found

    async def get_binding(self, name: str) -> policy_service_pb2.PolicyBinding:
        async with policy_manager_client(self.cluster) as manager:
            found = await manager.get_policy_binding(name)
        if found is None:
            raise LookupError(f"PolicyBinding/{name} is missing")
        return found

    async def ensure_basic_binding(self, sandbox: environment_service_pb2.EnvironmentDescriptor) -> list[str]:
        async with policy_client(self.cluster) as client:
            if not sandbox.identity_uid:
                raise ValueError("Sandbox Identity UID is required to watch its PolicyBindings")
            bindings = await client.bindings_for_identity(sandbox.identity_uid)
        names = [
            binding.identity.name
            for binding in bindings
            if any(ref.name == "basic-identity" for ref in binding.spec.policy_set_refs)
        ]
        if not names:
            names = [
                await self.create_binding(
                    f"{sandbox.target.name}-delegation-basic", sandbox=sandbox, policy_sets=["basic-identity"]
                )
            ]
        return names

    async def bind(
        self, sandbox: environment_service_pb2.EnvironmentDescriptor, name: str, auto_approve: list[dict[str, Any]]
    ) -> tuple[str, str]:
        """Create and bind an Action policy set to `sandbox`'s Identity."""
        suffix = uuid4().hex[:8]
        set_name = await self.create_policy_set(f"systest-{name}-{suffix}", auto_approve)
        binding_name = await self.create_binding(
            f"{sandbox.target.name}-{name}-{suffix}", sandbox=sandbox, policy_sets=[set_name]
        )
        return set_name, binding_name

    async def expire_binding(self, name: str) -> None:
        """Set the binding's expiry in the past and wait for the sweeper to remove it."""
        past = (datetime.now(UTC) - timedelta(minutes=1)).isoformat().replace("+00:00", "Z")
        async with policy_manager_client(self.cluster) as manager:
            binding = await manager.get_policy_binding(name)
            if binding is None:
                return
            await manager.update_policy_binding(
                name, binding.identity.uid, {**MessageToDict(binding.spec), "expiresAt": past}
            )
            async for attempt in policy_sync_attempts(PolicyBindingPresentError):
                with attempt:
                    if await manager.get_policy_binding(name) is not None:
                        raise PolicyBindingPresentError(f"PolicyBinding/{name}")

    async def wait_ready(self, name: str, condition_type: str) -> None:
        """Wait until the named condition is True for the binding's current generation."""
        with tracer.start_as_current_span("system_test.policy_ready"):
            async with policy_manager_client(self.cluster) as manager:
                async for attempt in policy_sync_attempts(PolicyObjectNotReadyError):
                    with attempt:
                        obj = await manager.get_policy_binding(name)
                        if obj is None:
                            raise PolicyObjectNotReadyError(f"PolicyBinding/{name} is missing")
                        if not any(
                            condition.type == condition_type
                            and condition.observed_generation == obj.generation
                            and condition.status == "True"
                            for condition in obj.status.conditions
                        ):
                            raise PolicyObjectNotReadyError(f"PolicyBinding/{name} generation {obj.generation}")

    async def wait_for_effective_policy(
        self,
        read_policy: Callable[[], Awaitable[action_service_pb2.CallerActionPolicy]],
        *,
        identity_name: str,
        binding_sets: dict[str, set[str]],
    ) -> None:
        """Wait until the Action Service's current view resolves each expected binding and PolicySet."""
        with tracer.start_as_current_span("system_test.effective_action_policy"):
            async for attempt in policy_sync_attempts(PolicyObjectNotReadyError):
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
                            | policy_service_pb2.ManagedServiceAccount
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
                            case "account":
                                record = await manager.get_managed_service_account(
                                    owned.name, create_idempotency_key=owned.key
                                )
                        if record is None:
                            continue
                        uid = record.identity.uid
                    match owned.kind:
                        case "set":
                            await manager.delete_policy_set(owned.name, record_uid=uid)
                        case "binding":
                            await manager.delete_policy_binding(owned.name, record_uid=uid)
                        case "credential":
                            await manager.delete_egress_credential(owned.name, record_uid=uid)
                        case "account":
                            await manager.delete_managed_service_account(owned.name, record_uid=uid)
                except BaseException as error:
                    failures.append(error)
        if failures:
            raise BaseExceptionGroup("Policy resource cleanup failed", failures)
