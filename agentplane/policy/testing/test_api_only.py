"""Exercise the production PolicyService binary using PostgreSQL and mTLS alone."""

from collections.abc import AsyncIterator
from datetime import UTC, datetime, timedelta
from pathlib import Path
from uuid import uuid4

import grpc
import pytest
import pytest_bazel

from agentplane.grpc.calls import ServiceError
from agentplane.net.peertls.config import ACTIONS_URI, EGRESS_PROXY_URI
from agentplane.policy.testing.policy_controller_process import (
    POLICY_MANAGER_URI,
    WRITER_URI,
    PolicyController,
    policy_controller,
)
from agentplane.policy.v1 import policy_service_pb2 as pb, policy_service_pb2_grpc as rpc
from agentplane.testing.postgres_url import go_postgres_url

# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//types_grpcio
# gazelle:include_dep @pypi//types_protobuf
pytest_plugins = ["testing.postgres_fixtures"]
_TIMEOUT = 10.0


@pytest.fixture
async def catalog(tmp_path: Path, empty_postgres_url: str) -> AsyncIterator[PolicyController]:
    async with policy_controller(
        None,
        policy_namespace="catalog",
        directory=tmp_path / "policy-service",
        client_uris={WRITER_URI, EGRESS_PROXY_URI},
        writer_uris=frozenset({WRITER_URI, ACTIONS_URI}),
        database_url=go_postgres_url(empty_postgres_url),
    ) as controller:
        yield controller


async def test_policy_cleanup_distinguishes_absent_and_replaced_records(catalog: PolicyController) -> None:
    name = "cleanup"
    key = str(uuid4())
    spec = {"rules": [{"type": "egress", "hosts": ["example.org"], "paths": ["/public"]}]}
    async with catalog.client(POLICY_MANAGER_URI) as manager:
        original = await manager.create_policy_set(name, spec, idempotency_key=key)
        assert await manager.get_policy_set(name, create_idempotency_key=key) == original
        await manager.delete_policy_set(name, record_uid=original.identity.uid)
        await manager.delete_policy_set(name, record_uid=original.identity.uid)
        assert await manager.get_policy_set(name) is None

        replacement = await manager.create_policy_set(name, spec, idempotency_key=str(uuid4()))
        assert await manager.get_policy_set(name, create_idempotency_key=key) is None
        with pytest.raises(ServiceError) as stale:
            await manager.delete_policy_set(name, record_uid=original.identity.uid)
        assert stale.value.code == grpc.StatusCode.ABORTED
        assert await manager.get_policy_set(name) == replacement


async def test_replacement_serves_records_after_the_controller_exits(catalog: PolicyController) -> None:
    """A controller that exits, as one does after losing its Lease, is replaced on the listener its clients dial."""
    identity = await catalog.create_identity("test-restart-survivor", "API-only test identity")
    await catalog.process.current.kill()
    # The listener stays open across generations: this call waits in its backlog for the replacement.
    assert await catalog.get_identity(identity.identity.name) == identity


async def test_identity_policy_watch(catalog: PolicyController) -> None:
    identity = await catalog.create_identity("test-agent", "API-only test identity")
    assert identity.identity.uid
    assert await catalog.get_identity(identity.identity.name) == identity

    async with catalog.client(POLICY_MANAGER_URI) as manager:
        policy = await manager.create_policy_set(
            "ordinary", {"rules": [{"type": "egress", "hosts": ["example.org"], "paths": ["/public"]}]}
        )
        assert policy.identity.uid
        assert await manager.get_policy_set(policy.identity.name) == policy

    async with (
        catalog.channel(EGRESS_PROXY_URI) as reader_channel,
        catalog.channel(WRITER_URI) as writer_channel,
        catalog.channel(POLICY_MANAGER_URI) as manager_channel,
    ):
        reader = rpc.PolicyServiceStub(reader_channel)
        writer = rpc.PolicyServiceStub(writer_channel)
        manager_rpc = rpc.PolicyServiceStub(manager_channel)
        grant = pb.GrantIdentityPolicyBindingRequest(
            identity_name=identity.identity.name, identity_uid=identity.identity.uid, policy_sets=[policy.identity.name]
        )
        with pytest.raises(grpc.aio.AioRpcError) as refused:
            await reader.GrantIdentityPolicyBinding(grant, timeout=_TIMEOUT)
        assert refused.value.code() == grpc.StatusCode.PERMISSION_DENIED

        stream = reader.WatchPolicyBindings(
            pb.WatchPolicyBindingsRequest(identity_uid=identity.identity.uid), timeout=30
        )
        frames = aiter(stream)
        try:
            assert (await anext(frames)).HasField("snapshot_complete")

            grant.identity_uid = str(uuid4())
            with pytest.raises(grpc.aio.AioRpcError) as stale:
                await writer.GrantIdentityPolicyBinding(grant, timeout=_TIMEOUT)
            assert stale.value.code() == grpc.StatusCode.NOT_FOUND
            grant.identity_uid = identity.identity.uid

            binding = (await writer.GrantIdentityPolicyBinding(grant, timeout=_TIMEOUT)).binding
            upsert = await anext(frames)
            assert upsert.HasField("upsert")
            assert upsert.upsert.identity == binding.identity
            assert [(ref.name, ref.uid) for ref in upsert.upsert.spec.policy_set_refs] == [("", policy.identity.uid)]
            subject = upsert.upsert.spec.subject.identity
            assert (subject.name, subject.uid) == ("", identity.identity.uid)
            assert upsert.upsert.subject_identity_uid == identity.identity.uid

            revoke = pb.DeletePolicyBindingRequest(name=binding.identity.name, record_uid=str(uuid4()))
            with pytest.raises(grpc.aio.AioRpcError) as stale:
                await manager_rpc.DeletePolicyBinding(revoke, timeout=_TIMEOUT)
            assert stale.value.code() == grpc.StatusCode.ABORTED
            revoke.record_uid = binding.identity.uid
            await manager_rpc.DeletePolicyBinding(revoke, timeout=_TIMEOUT)
            removed = await anext(frames)
            assert removed.HasField("removed")
            assert removed.removed == binding.identity

            # The sweep fallback is 60 s; withdrawal before the watch's deadline requires the expiry timer.
            grant.expires_at.FromDatetime(datetime.now(UTC) + timedelta(seconds=4))
            expiring = (await writer.GrantIdentityPolicyBinding(grant, timeout=_TIMEOUT)).binding
            upsert = await anext(frames)
            assert upsert.HasField("upsert")
            assert upsert.upsert.identity == expiring.identity
            removed = await anext(frames)
            assert removed.HasField("removed")
            assert removed.removed == expiring.identity
        finally:
            stream.cancel()

        await writer.DeleteIdentity(
            pb.DeleteIdentityRequest(
                name=identity.identity.name, namespace=identity.identity.namespace, uid=identity.identity.uid
            ),
            timeout=_TIMEOUT,
        )
        assert await catalog.get_identity(identity.identity.name) is None


async def test_sandbox_grants_require_live_cluster_evidence(catalog: PolicyController) -> None:
    async with catalog.channel(ACTIONS_URI) as channel:
        actions = rpc.PolicyServiceStub(channel)
        sandbox_uid = str(uuid4())
        launcher = pb.PutSandboxLauncherGrantRequest(environment_uid=sandbox_uid, grants=["get_session"])
        launcher.subject.namespace = catalog.namespace
        launcher.subject.name = "test-account"
        with pytest.raises(grpc.aio.AioRpcError) as unavailable:
            await actions.PutSandboxLauncherGrant(launcher, timeout=_TIMEOUT)
        assert unavailable.value.code() == grpc.StatusCode.UNAVAILABLE

        with pytest.raises(grpc.aio.AioRpcError) as unavailable:
            await actions.RevokeSandboxPolicyBinding(
                pb.RevokeSandboxPolicyBindingRequest(
                    environment_uid=sandbox_uid, binding_name="test-binding", binding_uid=str(uuid4())
                ),
                timeout=_TIMEOUT,
            )
        assert unavailable.value.code() == grpc.StatusCode.UNAVAILABLE


async def test_workload_lookup_requires_an_explicit_reader_scope(catalog: PolicyController) -> None:
    async with catalog.channel(EGRESS_PROXY_URI) as channel:
        reader = rpc.PolicyServiceStub(channel)
        with pytest.raises(grpc.aio.AioRpcError) as denied:
            await reader.ResolveWorkloadCredential(
                pb.ResolveWorkloadCredentialRequest(uri="spiffe://agentplane/catalog/test-agent/test-id"),
                timeout=_TIMEOUT,
            )
        assert denied.value.code() == grpc.StatusCode.PERMISSION_DENIED


if __name__ == "__main__":
    pytest_bazel.main()
