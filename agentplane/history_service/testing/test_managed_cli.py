"""Identity-scoped History reads through the built CLI and sidecar."""

import asyncio
import json
import ssl
import subprocess
from pathlib import Path
from uuid import UUID, uuid4

import pytest_bazel
from python.runfiles import Runfiles

from agentplane.egress.sidecar.config_pb2 import PlatformRoute, RouteTransport
from agentplane.egress.testing.sidecar_process import sidecar_process, sidecar_proxy
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService
from agentplane.net.peertls.config import EGRESS_PROXY_URI, HISTORY_SERVICE_URI
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI
from agentplane.proto import event_log_pb2, event_pb2, identity_pb2, session_pb2
from agentplane.testing.cli_services import rpc_services_env
from agentplane.testing.tls import issue_workload_leaf, server_tls_context

# gazelle:include_dep :fixtures
# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep @pypi//protobuf
pytest_plugins = (
    "agentplane.history_service.testing.fixtures",
    "agentplane.testing.kubernetes_apiserver_fixtures",
    "testing.postgres_fixtures",
)

_CLI = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/cli/cmd/agentplane_/agentplane"


async def test_session_history_is_scoped_to_the_workload_identity_uid(
    history_service: GoHistoryService, tmp_path: Path
) -> None:
    entry = event_log_pb2.EventEntry(
        cursor=1,
        origin=event_log_pb2.EventOrigin(source_id="test-runner", sequence=1),
        event=event_pb2.Event(harness_stderr=event_pb2.HarnessStderr(data=b"retained")),
    )

    async def retain(identity: policy_service_pb2.PolicyResourceIdentity) -> UUID:
        session = uuid4()
        attached = session_pb2.Attached(execution_identity=identity_pb2.Identity(name=identity.name, uid=identity.uid))
        assert await history_service.push(session, [entry], attached=attached) == 1
        return session

    async with history_service.policy_controller.client(POLICY_MANAGER_URI) as manager:
        await manager.create_policy_set(
            "reader", {"grants": [{"http": {"hosts": ["example.test"], "methods": ["GET"]}}]}
        )
    async with history_service.policy_controller.client() as policy:
        predecessor = await policy.create_identity("reader", "First reader Identity")
        await policy.grant_identity_policy_binding(predecessor, ["reader"])
        (binding,) = await policy.bindings_for_identity(predecessor.identity.uid)
        old_session = await retain(predecessor.identity)
        await history_service.revoke_writer(
            WRITER, identity_name=predecessor.identity.name, identity_uid=predecessor.identity.uid
        )
        await policy.delete_identity(predecessor)
        assert await policy.get_identity(predecessor.identity.name) is None
        assert await policy.get_policy_binding(binding.identity.name) is None
        assert list((await history_service.reader.read_session_events(str(old_session), limit=1)).entries) == [entry]
        current = await policy.create_identity(predecessor.identity.name, "Replacement reader Identity")
        assert current.identity.uid != predecessor.identity.uid
        own_session = await retain(current.identity)
        other = await policy.create_identity("other", "Different reader Identity")
        other_session = await retain(other.identity)

    certificate = await history_service.writer_certificate(
        WRITER, identity_name=current.identity.name, identity_uid=current.identity.uid
    )
    ca_file = history_service.history_tls.ca_file
    proxy_tls = server_tls_context(*issue_workload_leaf(history_service.svid_ca, EGRESS_PROXY_URI, tmp_path))
    proxy_tls.load_verify_locations(cafile=str(ca_file))
    proxy_tls.verify_mode = ssl.CERT_REQUIRED
    async with history_ingress(history_service.ingress_target, proxy_tls=proxy_tls) as ingress:
        assert ingress.svid is not None
        async with sidecar_process(
            proxy=sidecar_proxy(ingress.svid.proxy_address, ca_file=ca_file, certificate=certificate),
            platform_routes={
                "history": PlatformRoute(
                    service_prefixes=["/agentplane.history_service.HistoryService/"],
                    upstream=ingress.target,
                    transport=RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=HISTORY_SERVICE_URI)),
                )
            },
        ) as sidecar:
            listener = sidecar.platform_route_listener

            def read(session: UUID) -> subprocess.CompletedProcess[str]:
                return subprocess.run(
                    [
                        _CLI,
                        "--json",
                        "rpc",
                        "history",
                        "ReadSessionEvents",
                        json.dumps({"sessionId": str(session), "limit": 100}),
                    ],
                    env=rpc_services_env(
                        {
                            "history": (
                                history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"],
                                f"http://{listener.host}:{listener.port}",
                            )
                        }
                    ),
                    capture_output=True,
                    text=True,
                    timeout=15,
                    check=False,
                )

            own = await asyncio.to_thread(read, own_session)
            assert own.returncode == 0, own
            assert json.loads(own.stdout)["entries"][0]["cursor"] == "1"
            for session in (old_session, other_session):
                denied = await asyncio.to_thread(read, session)
                assert denied.returncode != 0, denied
                error = json.loads(denied.stderr)["error"]
                assert error["code"] == "NOT_FOUND", denied
                assert error["source"] == "grpc", denied


if __name__ == "__main__":
    pytest_bazel.main()
