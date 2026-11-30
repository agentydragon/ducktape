"""The Identity operations tests call on PolicyService as the App does, over a channel the caller opened."""

from __future__ import annotations

from collections.abc import Sequence

import grpc

from agentplane.grpc.calls import ServiceError, call_unary
from agentplane.policy.v1 import policy_service_pb2, policy_service_pb2_grpc

# gazelle:include_dep @pypi//protobuf


class PolicyClient:
    """PolicyService's Identity operations over `channel`, which the caller owns; each call times out after `timeout_s`."""

    def __init__(self, channel: grpc.aio.Channel, *, timeout_s: float) -> None:
        self._service: policy_service_pb2_grpc.PolicyServiceAsyncStub = policy_service_pb2_grpc.PolicyServiceStub(
            channel
        )
        self._timeout_s = timeout_s

    async def create_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """The Identity as the store assigned it: its UID is a UUID in database mode, the API server's in Kubernetes mode."""
        response = await call_unary(
            self._service.CreateIdentity,
            policy_service_pb2.CreateIdentityRequest(name=name, description=description),
            timeout_s=self._timeout_s,
        )
        return response.identity

    async def get_identity(self, name: str) -> policy_service_pb2.Identity | None:
        """The Identity `name`, or None when there is none."""
        try:
            response = await call_unary(
                self._service.GetIdentity, policy_service_pb2.GetIdentityRequest(name=name), timeout_s=self._timeout_s
            )
        except ServiceError as error:
            if error.code == grpc.StatusCode.NOT_FOUND:
                return None
            raise
        return response.identity

    async def ensure_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """The Identity `name`, created when absent; safe when another caller creates it first."""
        if (existing := await self.get_identity(name)) is not None:
            return existing
        try:
            return await self.create_identity(name, description)
        except ServiceError as error:
            if error.code != grpc.StatusCode.ALREADY_EXISTS:
                raise
        raced = await self.get_identity(name)
        if raced is None:
            raise LookupError(f"Identity {name=} was created concurrently and deleted again")
        return raced

    async def grant_identity_policy_binding(
        self, identity: policy_service_pb2.Identity, policy_sets: Sequence[str]
    ) -> None:
        """Bind `policy_sets` to this incarnation of `identity`; the binding is owned by it."""
        await call_unary(
            self._service.GrantIdentityPolicyBinding,
            policy_service_pb2.GrantIdentityPolicyBindingRequest(
                identity_name=identity.identity.name,
                identity_uid=identity.identity.uid,
                policy_sets=sorted(policy_sets),
            ),
            timeout_s=self._timeout_s,
        )

    async def delete_identity(self, identity: policy_service_pb2.Identity) -> None:
        """Delete this incarnation of `identity`; an Identity already gone is not an error."""
        try:
            await call_unary(
                self._service.DeleteIdentity,
                policy_service_pb2.DeleteIdentityRequest(
                    namespace=identity.identity.namespace, name=identity.identity.name, uid=identity.identity.uid
                ),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise
