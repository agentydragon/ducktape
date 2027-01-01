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
from dataclasses import dataclass, replace
from pathlib import Path

import grpc
from google.protobuf import duration_pb2, json_format
from kubernetes_asyncio import client as k8s_client
from kubernetes_asyncio.config import new_client_from_config
from python.runfiles import Runfiles

from agentplane.controlplane.environments.api import environment_service_pb2_grpc as rpc
from agentplane.controlplane.environments.testing.environment_service_endpoint import (
    EnvironmentServiceEndpoint,
    environment_service_endpoint,
)
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SESSIONS_URI,
)
from agentplane.policy import config_pb2
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.service_callers import service_caller_methods
from agentplane.policy.settings import CONFIG_FILE_ENV, DATABASE_URL_ENV
from agentplane.policy.testing.policy_client import PolicyClient
from agentplane.testing.certificate_crd import install_certificate_crd
from agentplane.testing.go_process import HttpReadiness, SupervisedGoProcess, supervised_go_process
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca, write_ca
from util.net import listen_tcp

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

_BINARY = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/policy/cmd/policy-controller_/policy-controller"
_GRACE_SECONDS = 10
_REQUEST_TIMEOUT_SECONDS = 10.0

# The services the test launchers start that read PolicyService: the App, the egress proxy, History, the Dispatcher
# the Environments service and GitHub Observer.
LAUNCHED_SERVICE_URIS: frozenset[str] = frozenset(
    {APP_URI, EGRESS_PROXY_URI, HISTORY_SERVICE_URI, SESSIONS_URI, ENVIRONMENT_CONTROLLER_URI, GITHUB_OBSERVER_URI}
)


# The launched service that writes Identities, as the App does in production.
WRITER_URI: str = APP_URI
POLICY_MANAGER_URI: str = CROSSPLANE_PROVIDER_AGENTPLANE_URI


@dataclass(frozen=True)
class PolicyController:
    """A running Policy Controller and the mutual-TLS peers it admits."""

    namespace: str
    environments_database_url: str | None
    environment_ca: CertificateAuthority | None
    environments: rpc.EnvironmentServiceStub | None
    # Replaced whenever it exits, as its Deployment would: losing its Lease to a stalled API server ends the process.
    process: SupervisedGoProcess
    _peers: Mapping[str, peertls_config_pb2.PolicyServicePeer]

    def peer(self, client_uri: str) -> peertls_config_pb2.PolicyServicePeer:
        """PolicyService as `client_uri` reaches it."""
        return self._peers[client_uri]

    @asynccontextmanager
    async def channel(self, uri: str) -> AsyncIterator[grpc.aio.Channel]:
        """Open a mutual-TLS PolicyService channel as the given service."""
        peer = self.peer(uri)
        tls = peer.tls
        root_certificates, private_key, certificate_chain = await asyncio.gather(
            *(asyncio.to_thread(Path(path).read_bytes) for path in (tls.ca_file, tls.key_file, tls.cert_file))
        )
        credentials = grpc.ssl_channel_credentials(
            root_certificates=root_certificates, private_key=private_key, certificate_chain=certificate_chain
        )
        async with grpc.aio.secure_channel(peer.target, credentials) as channel:
            yield channel

    @asynccontextmanager
    async def client(self, uri: str = WRITER_URI) -> AsyncIterator[PolicyClient]:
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


# Runs the EnvironmentService of a controller's namespace on the endpoint the controller's Environment checks read. Its
# module runs Policy Controllers itself, so the fixture that owns the registry supplies it.
type Environments = Callable[
    [PolicyController, EnvironmentServiceEndpoint, bool, bool], AbstractAsyncContextManager[rpc.EnvironmentServiceStub]
]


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
        workload_readers: frozenset[str] = frozenset(),
        workload_reader_namespaces: Mapping[str, Set[str]] | None = None,
    ) -> None:
        self._kubeconfig = kubeconfig
        self._database_url = database_url
        self._environments_url = environments_database_url
        self._environments = environments
        self._directory = directory
        self._stack = stack
        self._workload_readers = workload_readers
        self._workload_reader_namespaces = {
            reader: frozenset(namespaces) for reader, namespaces in (workload_reader_namespaces or {}).items()
        }
        self._serving: dict[str, PolicyController] = {}
        self._serving_workload_reader_namespaces: dict[str, Mapping[str, frozenset[str]]] = {}
        self._serving_workload_namespaces: dict[str, frozenset[str]] = {}

    async def serving(
        self,
        namespace: str,
        *,
        workload_readers: frozenset[str] = frozenset(),
        workload_reader_namespaces: Mapping[str, Set[str]] | None = None,
        workload_registrations: bool = False,
        observe_runtime: bool = False,
    ) -> PolicyController:
        """The controller of `namespace`, started on first request, admitting `LAUNCHED_SERVICE_URIS`, with the
        namespace's EnvironmentService, which its Environment checks read.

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
                    client_uris=LAUNCHED_SERVICE_URIS | reader_namespaces.keys(),
                    database_url=self._database_url,
                    workload_issuer="test-workload-issuer" if workload_namespaces else None,
                    workload_namespaces=workload_namespaces,
                    workload_reader_namespaces=reader_namespaces,
                    environments=(endpoint, self._environments_url),
                )
            )
            stub = await self._stack.enter_async_context(
                self._environments(controller, endpoint, namespace in workload_namespaces, observe_runtime)
            )
            self._serving[namespace] = replace(controller, environments=stub)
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
    client_uris: Set[str],
    database_url: str,
    writer_uris: frozenset[str] = frozenset({WRITER_URI}),
    claim_owner_kinds: Mapping[str, config_pb2.ClaimOwnerKind] | None = None,
    workload_issuer: str | None = None,
    workload_namespaces: Set[str] = frozenset(),
    workload_reader_namespaces: Mapping[str, Set[str]] | None = None,
    environments: tuple[EnvironmentServiceEndpoint, str] | None = None,
) -> AsyncIterator[PolicyController]:
    """The Policy Controller's mutual-TLS PolicyService, for the context's life.

    It serves Identities and policy objects in `policy_namespace`. Each service has a certificate
    from the controller's own CA, including the manager used to seed policy for tests. `directory` is created here
    and holds the certificates and config. `database_url` is the controller's own PostgreSQL database (lib/pq
    syntax), which it migrates at startup. With no kubeconfig it runs the catalog API without starting Kubernetes reconciliation.

    With a `workload_issuer`, it keeps workload registrations in that database, and the Environment Controller and the
    Crossplane provider may request them in every one of `workload_namespaces`. With `environments`, which a
    kubeconfig requires, its Environment checks read that EnvironmentService, which serves those records.
    """
    if kubeconfig is not None:
        await _ensure_namespace(kubeconfig, policy_namespace)
        if workload_issuer is not None:
            await install_certificate_crd(kubeconfig)
    ca = make_ca("policy controller test services")
    await asyncio.to_thread(directory.mkdir, parents=True)
    server_cert, server_key = issue_workload_leaf(ca, POLICY_CONTROLLER_URI, directory, dns_name="localhost")
    scoped_readers = workload_reader_namespaces or {}
    claims = claim_owner_kinds or {}
    client_files = await asyncio.to_thread(
        _issue_clients,
        ca,
        client_uris | writer_uris | claims.keys() | scoped_readers.keys() | {POLICY_MANAGER_URI},
        directory / "client",
    )
    ca_file, _ = write_ca(ca, directory, "ca")
    # Both listeners are inherited: a port released before the child binds can be taken by a parallel test.
    with listen_tcp() as probe, listen_tcp() as grpc_listener:
        settings = config_pb2.Settings(
            policy_namespace=policy_namespace,
            kubernetes=config_pb2.Kubernetes(
                environment_service=environments[0].policy_controller_peer() if environments is not None else None,
                workload_issuance=config_pb2.WorkloadIssuance(issuer=workload_issuer, namespaces=workload_namespaces)
                if workload_issuer is not None
                else None,
            )
            if kubeconfig is not None
            else None,
            metrics_bind_address="0",
            health_probe_bind_address=f"fd:{probe.socket.fileno()}",
            rpc=listener_pb2.Listener(
                listen_address=f"fd:{grpc_listener.socket.fileno()}",
                tls=listener_pb2.TLS(cert_file=str(server_cert), key_file=str(server_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            service_caller_methods=service_caller_methods(
                readers=client_uris | {POLICY_MANAGER_URI}, writers=writer_uris, managers=[POLICY_MANAGER_URI]
            ),
            claim_owner_kinds=claims,
            workload_reader_scopes={
                caller: config_pb2.Namespaces(namespaces=sorted(namespaces))
                for caller, namespaces in scoped_readers.items()
            },
            workload_writer_namespaces=config_pb2.WorkloadWriterNamespaces(
                environment_controller=workload_namespaces, standing=workload_namespaces
            )
            if workload_issuer is not None
            else None,
            database_max_connections=4,
            binding_sweep_interval=duration_pb2.Duration(seconds=60),
            policy_expiry_interval=duration_pb2.Duration(seconds=60),
        )
        config = directory / "policy-controller.yaml"
        config.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))
        async with supervised_go_process(
            _BINARY,
            env={CONFIG_FILE_ENV: str(config), DATABASE_URL_ENV: database_url}
            | ({"KUBECONFIG": str(kubeconfig)} if kubeconfig is not None else {}),
            log_name="policy-controller",
            readiness=HttpReadiness(url=f"http://127.0.0.1:{probe.port}/readyz"),
            grace_s=_GRACE_SECONDS,
            pass_fds=(probe.socket.fileno(), grpc_listener.socket.fileno()),
        ) as process:
            yield PolicyController(
                namespace=policy_namespace,
                environments=None,
                process=process,
                environment_ca=environments[0].ca if environments else None,
                environments_database_url=environments[1] if environments is not None else None,
                _peers={
                    uri: peertls_config_pb2.PolicyServicePeer(
                        target=f"localhost:{grpc_listener.port}",
                        tls=peertls_config_pb2.ClientTLS(
                            ca_file=str(ca_file),
                            server_uri=POLICY_CONTROLLER_URI,
                            cert_file=str(cert_file),
                            key_file=str(key_file),
                            client_uri=uri,
                        ),
                    )
                    for uri, (cert_file, key_file) in client_files.items()
                },
            )


def _issue_clients(ca: CertificateAuthority, client_uris: Set[str], directory: Path) -> dict[str, tuple[Path, Path]]:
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
