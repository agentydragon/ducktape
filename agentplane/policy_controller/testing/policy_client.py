"""PolicyService operations over a channel supplied by a test launcher."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any

import grpc
from google.protobuf.json_format import ParseDict

from agentplane.grpc.calls import ServiceError, call_unary
from agentplane.policy.v1 import policy_service_pb2, policy_service_pb2_grpc

# gazelle:include_dep @pypi//protobuf


class PolicyClient:
    """Use the caller-owned PolicyService channel with deadlines for unary RPCs."""

    def __init__(self, channel: grpc.aio.Channel, *, timeout_s: float) -> None:
        self._service: policy_service_pb2_grpc.PolicyServiceAsyncStub = policy_service_pb2_grpc.PolicyServiceStub(
            channel
        )
        self._timeout_s = timeout_s

    async def create_egress_credential(
        self, name: str, spec: Mapping[str, Any], *, idempotency_key: str = ""
    ) -> policy_service_pb2.EgressCredential:
        request = policy_service_pb2.CreateEgressCredentialRequest(name=name, idempotency_key=idempotency_key)
        ParseDict(dict(spec), request.spec)
        response = await call_unary(self._service.CreateEgressCredential, request, timeout_s=self._timeout_s)
        return response.record

    async def get_egress_credential(
        self, name: str, *, create_idempotency_key: str = ""
    ) -> policy_service_pb2.EgressCredential | None:
        try:
            response = await call_unary(
                self._service.GetEgressCredential,
                policy_service_pb2.GetEgressCredentialRequest(name=name, create_idempotency_key=create_idempotency_key),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code == grpc.StatusCode.NOT_FOUND:
                return None
            raise
        return response.record

    async def delete_egress_credential(self, name: str, *, record_uid: str) -> None:
        try:
            await call_unary(
                self._service.DeleteEgressCredential,
                policy_service_pb2.DeleteEgressCredentialRequest(name=name, record_uid=record_uid),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise

    async def create_managed_service_account(
        self, name: str, spec: Mapping[str, Any], *, idempotency_key: str = ""
    ) -> policy_service_pb2.ManagedServiceAccount:
        request = policy_service_pb2.CreateManagedServiceAccountRequest(name=name, idempotency_key=idempotency_key)
        # A standing account has no spec fields, but the RPC requires the spec message.
        request.spec.SetInParent()
        ParseDict(dict(spec), request.spec)
        response = await call_unary(self._service.CreateManagedServiceAccount, request, timeout_s=self._timeout_s)
        return response.record

    async def get_managed_service_account(
        self, name: str, *, create_idempotency_key: str = ""
    ) -> policy_service_pb2.ManagedServiceAccount | None:
        try:
            response = await call_unary(
                self._service.GetManagedServiceAccount,
                policy_service_pb2.GetManagedServiceAccountRequest(
                    name=name, create_idempotency_key=create_idempotency_key
                ),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code == grpc.StatusCode.NOT_FOUND:
                return None
            raise
        return response.record

    async def delete_managed_service_account(self, name: str, *, record_uid: str) -> None:
        try:
            await call_unary(
                self._service.DeleteManagedServiceAccount,
                policy_service_pb2.DeleteManagedServiceAccountRequest(name=name, record_uid=record_uid),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise

    async def create_policy_set(
        self, name: str, spec: Mapping[str, Any], *, idempotency_key: str = ""
    ) -> policy_service_pb2.PolicySet:
        request = policy_service_pb2.CreatePolicySetRequest(name=name, idempotency_key=idempotency_key)
        ParseDict(dict(spec), request.spec)
        response = await call_unary(self._service.CreatePolicySet, request, timeout_s=self._timeout_s)
        return response.policy_set

    async def create_policy_binding(
        self, name: str, spec: Mapping[str, Any], *, idempotency_key: str = ""
    ) -> policy_service_pb2.PolicyBinding:
        request = policy_service_pb2.CreatePolicyBindingRequest(name=name, idempotency_key=idempotency_key)
        ParseDict(dict(spec), request.spec)
        response = await call_unary(self._service.CreatePolicyBinding, request, timeout_s=self._timeout_s)
        return response.binding

    async def get_policy_set(
        self, name: str, *, create_idempotency_key: str = ""
    ) -> policy_service_pb2.PolicySet | None:
        try:
            response = await call_unary(
                self._service.GetPolicySet,
                policy_service_pb2.GetPolicySetRequest(name=name, create_idempotency_key=create_idempotency_key),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code == grpc.StatusCode.NOT_FOUND:
                return None
            raise
        return response.policy_set

    async def get_policy_binding(
        self, name: str, *, create_idempotency_key: str = ""
    ) -> policy_service_pb2.PolicyBinding | None:
        try:
            response = await call_unary(
                self._service.GetPolicyBinding,
                policy_service_pb2.GetPolicyBindingRequest(name=name, create_idempotency_key=create_idempotency_key),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code == grpc.StatusCode.NOT_FOUND:
                return None
            raise
        return response.binding

    async def update_policy_binding(
        self, name: str, record_uid: str, spec: Mapping[str, Any]
    ) -> policy_service_pb2.PolicyBinding:
        request = policy_service_pb2.UpdatePolicyBindingRequest(name=name, record_uid=record_uid)
        ParseDict(dict(spec), request.spec)
        response = await call_unary(self._service.UpdatePolicyBinding, request, timeout_s=self._timeout_s)
        return response.binding

    async def delete_policy_set(self, name: str, *, record_uid: str | None = None) -> None:
        if record_uid is None:
            if (found := await self.get_policy_set(name)) is None:
                return
            record_uid = found.identity.uid
        try:
            await call_unary(
                self._service.DeletePolicySet,
                policy_service_pb2.DeletePolicySetRequest(name=name, record_uid=record_uid),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise

    async def delete_policy_binding(self, name: str, *, record_uid: str | None = None) -> None:
        if record_uid is None:
            if (found := await self.get_policy_binding(name)) is None:
                return
            record_uid = found.identity.uid
        try:
            await call_unary(
                self._service.DeletePolicyBinding,
                policy_service_pb2.DeletePolicyBindingRequest(name=name, record_uid=record_uid),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise

    async def bindings_for_identity(self, name: str) -> list[policy_service_pb2.PolicyBinding]:
        frames = self._service.WatchPolicyBindings(
            policy_service_pb2.WatchPolicyBindingsRequest(identity=name), timeout=self._timeout_s
        )
        result: list[policy_service_pb2.PolicyBinding] = []
        try:
            async for frame in frames:
                if frame.HasField("snapshot_complete"):
                    return result
                result.extend(frame.snapshot.bindings)
        finally:
            frames.cancel()
        raise RuntimeError(f"PolicyBinding watch for {name!r} ended before its snapshot completed")

    async def create_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """The Identity as PostgreSQL assigned it, with its stable UID."""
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

    async def ensure_workload_registration(
        self, request: policy_service_pb2.EnsureWorkloadRegistrationRequest
    ) -> policy_service_pb2.EnsureWorkloadRegistrationResponse:
        return await call_unary(self._service.EnsureWorkloadRegistration, request, timeout_s=self._timeout_s)

    async def inspect_workload_registration(
        self, owner: policy_service_pb2.WorkloadRegistrationOwner
    ) -> policy_service_pb2.InspectWorkloadRegistrationResponse | None:
        try:
            return await call_unary(
                self._service.InspectWorkloadRegistration,
                policy_service_pb2.InspectWorkloadRegistrationRequest(owner=owner),
                timeout_s=self._timeout_s,
            )
        except ServiceError as error:
            if error.code != grpc.StatusCode.NOT_FOUND:
                raise
            return None

    async def revoke_workload_registration(
        self, owner: policy_service_pb2.WorkloadRegistrationOwner, *, record_uid: str
    ) -> None:
        await call_unary(
            self._service.RevokeWorkloadRegistration,
            policy_service_pb2.RevokeWorkloadRegistrationRequest(owner=owner, record_uid=record_uid),
            timeout_s=self._timeout_s,
        )

    async def revoke_action_box_registration(
        self, owner: policy_service_pb2.WorkloadRegistrationOwner, *, record_uid: str, pod_uid: str, credential_id: str
    ) -> None:
        """Revoke an Action box's registration as the Action Service's dispose does, keeping its Pod."""
        await call_unary(
            self._service.RevokeActionBoxWorkloadRegistration,
            policy_service_pb2.RevokeActionBoxWorkloadRegistrationRequest(
                owner=owner, record_uid=record_uid, pod_uid=pod_uid, credential_id=credential_id
            ),
            timeout_s=self._timeout_s,
        )

    async def ensure_standing_registration(
        self, owner: policy_service_pb2.StandingWorkloadRegistration, *, identity_name: str
    ) -> policy_service_pb2.PolicyResourceIdentity:
        response = await call_unary(
            self._service.EnsureStandingWorkloadRegistration,
            policy_service_pb2.EnsureStandingWorkloadRegistrationRequest(owner=owner, identity_name=identity_name),
            timeout_s=self._timeout_s,
        )
        return response.registration

    async def get_standing_registration(
        self, owner: policy_service_pb2.StandingWorkloadRegistration
    ) -> policy_service_pb2.StandingWorkloadRegistrationView:
        return await call_unary(self._service.GetStandingWorkloadRegistration, owner, timeout_s=self._timeout_s)

    async def revoke_standing_registration(
        self, owner: policy_service_pb2.StandingWorkloadRegistration, *, record_uid: str
    ) -> None:
        await call_unary(
            self._service.RevokeStandingWorkloadRegistration,
            policy_service_pb2.RevokeStandingWorkloadRegistrationRequest(owner=owner, record_uid=record_uid),
            timeout_s=self._timeout_s,
        )
