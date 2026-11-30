"""Run the built Policy Controller for consumer tests, serving PolicyService over the test API server's Identities.

The Component tier runs real neighbours (docs/test_tiers.md), so a Go service that resolves Identities through
PolicyService is tested against the controller that serves it in production. The controller also runs its
reconcilers, which act on any PolicyBindings, grants or accounts a test creates, so a test runs at most one controller
per API server and policy namespace: `PolicyControllers` starts it once and every launcher takes the resulting
`PolicyController` as an explicit parameter.
"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Mapping, Set
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
import yaml
from kubernetes_asyncio import client as k8s_client
from kubernetes_asyncio.config import new_client_from_config
from python.runfiles import Runfiles

from agentplane.net.peertls.config import (
    APP_URI,
    EGRESS_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    PolicyServicePeer,
    ServerTLSListener,
    ServiceSPIFFEID,
)
from agentplane.policy.v1 import policy_service_pb2, policy_service_pb2_grpc
from agentplane.policy_controller.settings import IdentityStore, Settings
from agentplane.testing.go_process import HttpReadiness, go_process
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca, write_ca
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import listen_tcp

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

_BINARY = (
    Runfiles.CreateOrRaise().root() / "ducktape/agentplane/policy_controller/cmd/policy-controller_/policy-controller"
)
_GRACE_SECONDS = 10

# The services the test launchers start that read PolicyService: the App, the egress proxy, History, the Dispatcher
# the Environments service and the Notification service.
LAUNCHED_SERVICE_URIS: frozenset[ServiceSPIFFEID] = frozenset(
    {APP_URI, EGRESS_PROXY_URI, HISTORY_SERVICE_URI, GATEWAY_SESSIONS_URI, SANDBOX_CONTROLLER_URI, NOTIFICATIONS_URI}
)


# The launched service that writes Identities, as the App does in production.
WRITER_URI: ServiceSPIFFEID = APP_URI


@dataclass(frozen=True)
class PolicyController:
    """A running Policy Controller and the mutual-TLS peers it admits."""

    namespace: str
    _peers: Mapping[ServiceSPIFFEID, PolicyServicePeer]

    def peer(self, client_uri: ServiceSPIFFEID) -> PolicyServicePeer:
        """PolicyService as `client_uri` reaches it."""
        return self._peers[client_uri]

    @asynccontextmanager
    async def _service(self) -> AsyncIterator[policy_service_pb2_grpc.PolicyServiceAsyncStub]:
        peer = self.peer(WRITER_URI)
        tls = peer.tls
        assert tls.key_file is not None
        assert tls.cert_file is not None
        credentials = grpc.ssl_channel_credentials(
            root_certificates=tls.ca_file.read_bytes(),
            private_key=tls.key_file.read_bytes(),
            certificate_chain=tls.cert_file.read_bytes(),
        )
        async with grpc.aio.secure_channel(peer.target, credentials) as channel:
            service: policy_service_pb2_grpc.PolicyServiceAsyncStub = policy_service_pb2_grpc.PolicyServiceStub(channel)
            yield service

    async def create_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """Create an Identity through PolicyService, as the App does, and return the record it assigned.

        Its UID is whatever the store assigns (a UUID in database mode, the API server's in Kubernetes mode).
        """
        async with self._service() as service:
            response = await service.CreateIdentity(
                policy_service_pb2.CreateIdentityRequest(name=name, description=description), timeout=10
            )
        return response.identity

    async def get_identity(self, name: str) -> policy_service_pb2.Identity | None:
        """The Identity `name`, or None when there is none."""
        async with self._service() as service:
            try:
                response = await service.GetIdentity(policy_service_pb2.GetIdentityRequest(name=name), timeout=10)
            except grpc.aio.AioRpcError as error:
                if error.code() == grpc.StatusCode.NOT_FOUND:
                    return None
                raise
        return response.identity


class PolicyControllers:
    """One test's Policy Controllers: at most one per policy namespace of its API server.

    The owning fixture creates it; launchers receive the `PolicyController` it serves, never the registry.
    """

    def __init__(
        self,
        kubeconfig: Path,
        directory: Path,
        stack: AsyncExitStack,
        *,
        database_url: str,
        identity_store: IdentityStore,
    ) -> None:
        self._kubeconfig = kubeconfig
        self._identity_store = identity_store
        self._database_url = database_url
        self._directory = directory
        self._stack = stack
        self._serving: dict[str, PolicyController] = {}

    async def serving(self, namespace: str) -> PolicyController:
        """The controller of `namespace`, started on first request, admitting `LAUNCHED_SERVICE_URIS`."""
        if namespace not in self._serving:
            self._serving[namespace] = await self._stack.enter_async_context(
                policy_controller(
                    self._kubeconfig,
                    policy_namespace=namespace,
                    directory=self._directory / f"policy-controller-{namespace}",
                    client_uris=LAUNCHED_SERVICE_URIS,
                    database_url=self._database_url,
                    identity_store=self._identity_store,
                )
            )
        return self._serving[namespace]


@asynccontextmanager
async def policy_controller(
    kubeconfig: Path,
    *,
    policy_namespace: str,
    directory: Path,
    client_uris: Set[ServiceSPIFFEID],
    database_url: str,
    identity_store: IdentityStore,
) -> AsyncIterator[PolicyController]:
    """The Policy Controller's mutual-TLS PolicyService, for the context's life.

    It reads the Identities and policy objects in `policy_namespace` of the API server `kubeconfig` reaches, and
    admits exactly `client_uris`, each with a certificate from the controller's own CA. `directory` is created here
    and holds the certificates and config. `database_url` is the controller's own PostgreSQL database (lib/pq
    syntax), which it migrates at startup. `identity_store` is where the Identity record lives. Start it through `PolicyControllers`, which keeps it to one per namespace.
    """
    await _ensure_namespace(kubeconfig, policy_namespace)
    ca = make_ca("policy controller test services")
    await asyncio.to_thread(directory.mkdir, parents=True)
    server_cert, server_key = issue_workload_leaf(ca, POLICY_CONTROLLER_URI, directory, dns_name="localhost")
    client_files = await asyncio.to_thread(_issue_clients, ca, client_uris, directory / "client")
    ca_file, _ = write_ca(ca, directory, "ca")
    # Both listeners are inherited: a port released before the child binds can be taken by a parallel test.
    with listen_tcp() as probe, listen_tcp() as grpc_listener:
        settings = Settings(
            policy_namespace=policy_namespace,
            subject_namespaces=frozenset({policy_namespace}),
            accounts_namespace=f"{policy_namespace}-accounts",
            metrics_bind_address="0",
            health_probe_bind_address=f"fd:{probe.socket.fileno()}",
            grpc_tls=ServerTLSListener(
                listen=f"fd:{grpc_listener.socket.fileno()}",
                cert_file=server_cert,
                key_file=server_key,
                client_ca_file=ca_file,
            ),
            reader_services=frozenset(client_uris),
            writer_services=frozenset({WRITER_URI}),
            identity_store=identity_store,
            database_max_connections=4,
            binding_sweep_interval_seconds=60,
        )
        config = directory / "policy-controller.yaml"
        config.write_text(yaml.safe_dump(settings.model_dump(mode="json", exclude_none=True), sort_keys=False))
        async with go_process(
            _BINARY,
            env={
                Settings.config_file_env: str(config),
                Settings.database_url_env: database_url,
                "KUBECONFIG": str(kubeconfig),
            },
            stderr=undeclared_outputs_dir() / f"policy-controller-{uuid4().hex}.log",
            readiness=HttpReadiness(url=f"http://127.0.0.1:{probe.port}/readyz"),
            grace_s=_GRACE_SECONDS,
            pass_fds=(probe.socket.fileno(), grpc_listener.socket.fileno()),
        ):
            yield PolicyController(
                namespace=policy_namespace,
                _peers={
                    uri: PolicyServicePeer(
                        target=f"localhost:{grpc_listener.port}",
                        tls=ClientTLS(
                            ca_file=ca_file,
                            server_uri=POLICY_CONTROLLER_URI,
                            cert_file=cert_file,
                            key_file=key_file,
                            client_uri=uri,
                        ),
                    )
                    for uri, (cert_file, key_file) in client_files.items()
                },
            )


def _issue_clients(
    ca: CertificateAuthority, client_uris: Set[ServiceSPIFFEID], directory: Path
) -> dict[ServiceSPIFFEID, tuple[Path, Path]]:
    files = {}
    for uri in sorted(client_uris):
        client_directory = directory / uri.rsplit("/", 1)[-1]
        client_directory.mkdir(parents=True)
        files[uri] = issue_workload_leaf(ca, uri, client_directory)
    return files


async def _ensure_namespace(kubeconfig: Path, namespace: str) -> None:
    """The controller's leader-election Lease lives here, so it must exist when the controller starts."""
    async with await new_client_from_config(config_file=str(kubeconfig)) as api:
        try:
            await k8s_client.CoreV1Api(api).create_namespace(
                k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace))
            )
        except k8s_client.ApiException as error:
            if error.status != 409:
                raise
