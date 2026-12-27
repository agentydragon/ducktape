"""Direct, explicitly authorized Egress decision reads for system tests."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from agentplane.egress.api import egress_admin_pb2 as pb, egress_admin_pb2_grpc as rpc
from agentplane.grpc.calls import dial
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import forward
from agentplane.system_tests.driver.tls import service_svid_credentials

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//grpcio
# gazelle:include_dep @pypi//types_grpcio
# gazelle:include_dep @pypi//types_protobuf


@asynccontextmanager
async def watch_client(cluster: Cluster, *, svid_secret: str) -> AsyncIterator[rpc.EgressAdminServiceAsyncStub]:
    """Read decisions over mTLS as the service identity in `svid_secret`."""
    credentials = await service_svid_credentials(cluster, svid_secret)
    async with (
        forward(cluster, "service/egress-admin", remote_port=8081) as target,
        dial(
            target, channel_credentials=credentials, server_name=f"egress-admin.{cluster.namespace}.svc.cluster.local"
        ) as channel,
    ):
        stub: rpc.EgressAdminServiceAsyncStub = rpc.EgressAdminServiceStub(channel)
        yield stub


async def snapshot_exact_identity(stub: rpc.EgressAdminServiceAsyncStub, identity_uid: str) -> list[pb.Decision]:
    return await _snapshot(stub, pb.DecisionFilter(identity_uid=identity_uid))


async def _snapshot(stub: rpc.EgressAdminServiceAsyncStub, decision_filter: pb.DecisionFilter) -> list[pb.Decision]:
    """The retained window: the watch's opening upserts through its first caught_up."""
    stream = stub.WatchDecisions(pb.WatchDecisionsRequest(filter=decision_filter))
    try:
        decisions: list[pb.Decision] = []
        while True:
            frame = await stream.read()
            if not isinstance(frame, pb.WatchDecisionsResponse):
                raise RuntimeError("Egress decision watch ended before its opening caught up")
            match frame.WhichOneof("frame"):
                case "upsert":
                    decisions.append(frame.upsert)
                case "caught_up":
                    return decisions
                case other:
                    raise RuntimeError(f"Egress decision watch sent {other=} before its opening caught up")
    finally:
        stream.cancel()
