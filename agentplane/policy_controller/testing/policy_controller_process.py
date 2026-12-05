"""Run the built Policy Controller with PostgreSQL and, optionally, a test Kubernetes API server.

The controller serves PolicyService and reconciles the native account resources and RBAC grants. Where it issues
workload credentials, it keeps their registrations in PostgreSQL and requests their Certificates from the API server.
A test starts one controller per policy namespace through PolicyControllers, then passes it to
the consumer launchers.
"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Callable, Mapping, Set
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
import yaml
from kubernetes_asyncio import client as k8s_client
from kubernetes_asyncio.config import new_client_from_config
from python.runfiles import Runfiles

from agentplane.environments.testing.environment_service_endpoint import (
    EnvironmentServiceEndpoint,
    environment_service_endpoint,
)
from agentplane.environments.testing.sandbox_records import SandboxRecords
from agentplane.net.peertls.config import (
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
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
from agentplane.policy.v1 import policy_service_pb2
from agentplane.policy_controller.settings import (
    ClaimOwnerKind,
    EnvironmentServicePeer,
    Settings,
    WorkloadRegistrationStore,
    WorkloadWriterNamespaces,
)
from agentplane.policy_controller.testing.policy_client import PolicyClient
from agentplane.testing.certificate_crd import certificate_crd_path
from agentplane.testing.go_process import HttpReadiness, go_process
from agentplane.testing.kubernetes_apiserver import kubernetes_api
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca, write_ca
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import listen_tcp

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

_BINARY = (
    Runfiles.CreateOrRaise().root() / "ducktape/agentplane/policy_controller/cmd/policy-controller_/policy-controller"
)
_GRACE_SECONDS = 10
_REQUEST_TIMEOUT_SECONDS = 10.0

# The services the test launchers start that read PolicyService: the App, the egress proxy, History, the Dispatcher
# the Environments service and the Notification service.
LAUNCHED_SERVICE_URIS: frozenset[ServiceSPIFFEID] = frozenset(
    {APP_URI, EGRESS_PROXY_URI, HISTORY_SERVICE_URI, GATEWAY_SESSIONS_URI, SANDBOX_CONTROLLER_URI, NOTIFICATIONS_URI}
)


# The launched service that writes Identities, as the App does in production.
WRITER_URI: ServiceSPIFFEID = APP_URI
POLICY_MANAGER_URI: ServiceSPIFFEID = CROSSPLANE_PROVIDER_AGENTPLANE_URI


@dataclass(frozen=True)
class PolicyController:
    """A running Policy Controller and the mutual-TLS peers it admits."""

    namespace: str
    # Where its namespace's Sandboxes are recorded, which its Sandbox checks read through the namespace's
    # EnvironmentService; None for a controller with no Kubernetes, which checks no Sandbox.
    sandbox_records: SandboxRecords | None
    _peers: Mapping[ServiceSPIFFEID, PolicyServicePeer]

    def peer(self, client_uri: ServiceSPIFFEID) -> PolicyServicePeer:
        """PolicyService as `client_uri` reaches it."""
        return self._peers[client_uri]

    @asynccontextmanager
    async def channel(self, uri: ServiceSPIFFEID) -> AsyncIterator[grpc.aio.Channel]:
        """Open a mutual-TLS PolicyService channel as the given service."""
        peer = self.peer(uri)
        tls = peer.tls
        assert tls.key_file is not None
        assert tls.cert_file is not None
        credentials = grpc.ssl_channel_credentials(
            root_certificates=tls.ca_file.read_bytes(),
            private_key=tls.key_file.read_bytes(),
            certificate_chain=tls.cert_file.read_bytes(),
        )
        async with grpc.aio.secure_channel(peer.target, credentials) as channel:
            yield channel

    @asynccontextmanager
    async def client(self, uri: ServiceSPIFFEID = WRITER_URI) -> AsyncIterator[PolicyClient]:
        async with self.channel(uri) as channel:
            yield PolicyClient(channel, timeout_s=_REQUEST_TIMEOUT_SECONDS)

    async def create_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """Create an Identity as the App does and return the record the store assigned."""
        async with self.client() as client:
            return await client.create_identity(name, description)

    async def get_identity(self, name: str) -> policy_service_pb2.Identity | None:
        """The Identity `name`, or None when there is none."""
        async with self.client() as client:
            return await client.get_identity(name)

    async def ensure_identity(self, name: str, description: str) -> policy_service_pb2.Identity:
        """The Identity `name`, created when absent."""
        async with self.client() as client:
            return await client.ensure_identity(name, description)


# Runs the EnvironmentService of a controller's namespace on the endpoint the controller's Sandbox checks read. Its
# module runs Policy Controllers itself, so the fixture that owns the registry supplies it.
type Environments = Callable[[PolicyController, EnvironmentServiceEndpoint], AbstractAsyncContextManager[object]]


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
        environments_database_url: str,
        environments: Environments,
        workload_readers: frozenset[ServiceSPIFFEID] = frozenset(),
        workload_reader_namespaces: Mapping[ServiceSPIFFEID, Set[str]] | None = None,
    ) -> None:
        self._kubeconfig = kubeconfig
        self._database_url = database_url
        self._sandbox_records = SandboxRecords(environments_database_url)
        self._environments = environments
        self._directory = directory
        self._stack = stack
        self._workload_readers = workload_readers
        self._workload_reader_namespaces = {
            reader: frozenset(namespaces) for reader, namespaces in (workload_reader_namespaces or {}).items()
        }
        self._serving: dict[str, PolicyController] = {}
        self._serving_workload_reader_namespaces: dict[str, Mapping[ServiceSPIFFEID, frozenset[str]]] = {}
        self._serving_workload_namespaces: dict[str, frozenset[str]] = {}

    @property
    def sandbox_records(self) -> SandboxRecords:
        """Where every namespace's Sandboxes are recorded, which its EnvironmentService serves."""
        return self._sandbox_records

    async def serving(
        self,
        namespace: str,
        *,
        workload_readers: frozenset[ServiceSPIFFEID] = frozenset(),
        workload_reader_namespaces: Mapping[ServiceSPIFFEID, Set[str]] | None = None,
        workload_registrations: bool = False,
    ) -> PolicyController:
        """The controller of `namespace`, started on first request, admitting `LAUNCHED_SERVICE_URIS`, with the
        namespace's EnvironmentService, which its Sandbox checks read.

        It issues workload credentials in every namespace a reader resolves them in, and in `namespace` itself with
        `workload_registrations`.
        """
        reader_namespaces = {reader: frozenset({namespace}) for reader in self._workload_readers | workload_readers}
        for reader, namespaces in self._workload_reader_namespaces.items():
            reader_namespaces[reader] = reader_namespaces.get(reader, frozenset()) | namespaces
        for reader, requested in (workload_reader_namespaces or {}).items():
            reader_namespaces[reader] = reader_namespaces.get(reader, frozenset()) | frozenset(requested)
        workload_namespaces = frozenset().union(*reader_namespaces.values()) | (
            {namespace} if workload_registrations else frozenset()
        )
        if namespace not in self._serving:
            endpoint = self._stack.enter_context(environment_service_endpoint())
            controller = await self._stack.enter_async_context(
                policy_controller(
                    self._kubeconfig,
                    policy_namespace=namespace,
                    directory=self._directory / f"policy-controller-{namespace}",
                    client_uris=LAUNCHED_SERVICE_URIS,
                    database_url=self._database_url,
                    workload_issuer="test-workload-issuer" if workload_namespaces else None,
                    workload_namespaces=workload_namespaces,
                    workload_reader_namespaces=reader_namespaces,
                    environments=(endpoint.policy_controller_peer(), self._sandbox_records),
                )
            )
            await self._stack.enter_async_context(self._environments(controller, endpoint))
            self._serving[namespace] = controller
            self._serving_workload_reader_namespaces[namespace] = reader_namespaces
            self._serving_workload_namespaces[namespace] = workload_namespaces
        else:
            started_scopes = self._serving_workload_reader_namespaces[namespace]
            missing_scopes = {
                reader: sorted(namespaces - started_scopes.get(reader, frozenset()))
                for reader, namespaces in reader_namespaces.items()
                if not namespaces <= started_scopes.get(reader, frozenset())
            }
            if missing_scopes:
                raise RuntimeError(
                    f"Policy Controller serving {namespace!r} was already started without workload reader "
                    f"namespaces {missing_scopes}"
                )
            if not workload_namespaces <= self._serving_workload_namespaces[namespace]:
                raise RuntimeError(
                    f"Policy Controller serving {namespace!r} was already started without workload namespaces "
                    f"{sorted(workload_namespaces - self._serving_workload_namespaces[namespace])}"
                )
        return self._serving[namespace]


@asynccontextmanager
async def policy_controller(
    kubeconfig: Path | None,
    *,
    policy_namespace: str,
    directory: Path,
    client_uris: Set[ServiceSPIFFEID],
    database_url: str,
    writer_uris: frozenset[ServiceSPIFFEID] = frozenset({WRITER_URI}),
    claim_owners: Mapping[ServiceSPIFFEID, ClaimOwnerKind] | None = None,
    workload_issuer: str | None = None,
    workload_namespaces: Set[str] = frozenset(),
    workload_reader_namespaces: Mapping[ServiceSPIFFEID, Set[str]] | None = None,
    environments: tuple[EnvironmentServicePeer, SandboxRecords] | None = None,
) -> AsyncIterator[PolicyController]:
    """The Policy Controller's mutual-TLS PolicyService, for the context's life.

    It serves Identities and policy objects in `policy_namespace`. Each service has a certificate
    from the controller's own CA, including the manager used to seed policy for tests. `directory` is created here
    and holds the certificates and config. `database_url` is the controller's own PostgreSQL database (lib/pq
    syntax), which it migrates at startup. With no kubeconfig it runs the catalog API without starting Kubernetes reconciliation.

    With a `workload_issuer`, it keeps workload registrations in that database, and the Sandbox Controller and the
    Crossplane provider may request them in every one of `workload_namespaces`. With `environments`, which a
    kubeconfig requires, its Sandbox checks read that EnvironmentService, which serves those records.
    """
    if kubeconfig is not None:
        await _ensure_namespace(kubeconfig, policy_namespace)
        if workload_issuer is not None:
            await _install_certificate_crd(kubeconfig)
    ca = make_ca("policy controller test services")
    await asyncio.to_thread(directory.mkdir, parents=True)
    server_cert, server_key = issue_workload_leaf(ca, POLICY_CONTROLLER_URI, directory, dns_name="localhost")
    scoped_readers = workload_reader_namespaces or {}
    claims = claim_owners or {}
    client_files = await asyncio.to_thread(
        _issue_clients,
        ca,
        client_uris | writer_uris | claims.keys() | scoped_readers.keys() | {POLICY_MANAGER_URI},
        directory / "client",
    )
    ca_file, _ = write_ca(ca, directory, "ca")
    # Both listeners are inherited: a port released before the child binds can be taken by a parallel test.
    with listen_tcp() as probe, listen_tcp() as grpc_listener:
        settings = Settings(
            policy_namespace=policy_namespace,
            kubernetes_enabled=kubeconfig is not None,
            subject_namespaces=frozenset({policy_namespace}) if kubeconfig is not None else frozenset(),
            accounts_namespace=f"{policy_namespace}-accounts" if kubeconfig is not None else None,
            metrics_bind_address="0",
            health_probe_bind_address=f"fd:{probe.socket.fileno()}",
            grpc_tls=ServerTLSListener(
                listen=f"fd:{grpc_listener.socket.fileno()}",
                cert_file=server_cert,
                key_file=server_key,
                client_ca_file=ca_file,
            ),
            reader_services=frozenset(client_uris | {POLICY_MANAGER_URI}),
            writer_services=writer_uris,
            claim_owners=claims,
            workload_issuer=workload_issuer,
            workload_namespaces=workload_namespaces,
            workload_reader_namespaces=scoped_readers,
            workload_registrations=WorkloadRegistrationStore.DATABASE
            if workload_issuer is not None
            else WorkloadRegistrationStore.KUBERNETES,
            workload_writer_namespaces=WorkloadWriterNamespaces(
                sandbox_controller=workload_namespaces, standing=workload_namespaces
            )
            if workload_issuer is not None
            else None,
            policy_manager_services=frozenset({POLICY_MANAGER_URI}),
            environment_service=environments[0] if environments is not None else None,
            database_max_connections=4,
            binding_sweep_interval_seconds=60,
        )
        config = directory / "policy-controller.yaml"
        config.write_text(yaml.safe_dump(settings.model_dump(mode="json", exclude_none=True), sort_keys=False))
        async with go_process(
            _BINARY,
            env={Settings.config_file_env: str(config), Settings.database_url_env: database_url}
            | ({"KUBECONFIG": str(kubeconfig)} if kubeconfig is not None else {}),
            stderr=undeclared_outputs_dir() / f"policy-controller-{uuid4().hex}.log",
            readiness=HttpReadiness(url=f"http://127.0.0.1:{probe.port}/readyz"),
            grace_s=_GRACE_SECONDS,
            pass_fds=(probe.socket.fileno(), grpc_listener.socket.fileno()),
        ):
            yield PolicyController(
                namespace=policy_namespace,
                sandbox_records=environments[1] if environments is not None else None,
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


async def _install_certificate_crd(kubeconfig: Path) -> None:
    """The controller requests a Certificate for each workload registration it issues."""
    definition = yaml.safe_load(await asyncio.to_thread(certificate_crd_path().read_text))
    async with kubernetes_api(kubeconfig) as api:
        await api.install_crds(definition)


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
