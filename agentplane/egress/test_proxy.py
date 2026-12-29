"""Black-box tests of the built Go `egress-proxy` process.

A real client goes through the binary to a scripted upstream. The proxy intercepts with a throwaway
CA the client trusts, verifies the upstream's certificate against a second throwaway CA, takes its
identity and policy from a real envtest API server, and appends decisions to PostgreSQL. Every
assertion is on what the client and the upstream actually saw.
"""

from __future__ import annotations

import asyncio
import datetime
import http.client
import io
import json
import ssl
import tarfile
import time
from collections import Counter
from collections.abc import AsyncIterator, Iterator
from contextlib import ExitStack, asynccontextmanager, contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from urllib.parse import urlsplit
from uuid import UUID, uuid4

import aiohttp
import grpc
import pytest
import pytest_bazel
import yaml
from aiohttp import web
from cryptography import x509
from google.protobuf.duration_pb2 import Duration
from kubernetes_asyncio import client as k8s_client
from more_itertools import one
from sqlalchemy import create_engine, text
from tenacity import AsyncRetrying, stop_after_attempt

from agentplane.controlplane.environments.api import environment_service_pb2 as env_pb
from agentplane.controlplane.environments.testing.controller_site import controller_site
from agentplane.egress.api import egress_rules_pb2, egress_rules_pb2_grpc
from agentplane.egress.config_pb2 import DecisionWatchQueues, Postgres, Settings, UpstreamPools
from agentplane.egress.resources import placeholder_of
from agentplane.egress.sidecar.config_pb2 import PlatformRoute, RouteTransport
from agentplane.egress.testing.go_replica import GoReplica, go_replica
from agentplane.egress.testing.policy_service import egress_policy_controller
from agentplane.egress.testing.sidecar_process import sidecar_process, sidecar_proxy
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import EGRESS_PROXY_URI, ENVIRONMENT_CONTROLLER_URI
from agentplane.policy.api import policy_service_pb2
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI, PolicyController
from agentplane.policy.testing.workload_registrations import (
    Registration,
    request_registration,
    request_standing_registration,
)
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.proto.identity_pb2 import Identity
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer, kubernetes_apiserver
from agentplane.testing.retry import exception_attempts
from agentplane.testing.tls import (
    CertificateAuthority,
    client_tls_context,
    issue_leaf,
    issue_workload_leaf,
    make_ca,
    server_tls_context,
    workload_uri,
    write_ca,
)
from testing.postgres import DatabaseNames
from testing.postgres_fixtures import start_postgres_container
from util.net import Listener

# Three namespaces, all different, so that a proxy reading one from the wrong one fails.
NAMESPACE = "agentplane-egress-test"
ENVIRONMENT_NAMESPACE = "agentplane-egress-test-environments"
CREDENTIALS_NAMESPACE = "agentplane-egress-test-credentials"
UPSTREAM_HOST = "localhost"
ENVIRONMENT_A = "sb-a"
ENVIRONMENT_B = "sb-b"
BINDING_B = f"{ENVIRONMENT_B}-private-policy"
# Workload Identities have distinct names from the Pod ServiceAccounts they run beside.
SUBJECT_A = f"{ENVIRONMENT_A}-identity"
SUBJECT_B = f"{ENVIRONMENT_B}-identity"


@dataclass
class RecordingUpstream:
    """HTTP and HTTPS listeners that record every request's method, path, and headers."""

    slow_started: asyncio.Event = field(default_factory=asyncio.Event)
    slow_release: asyncio.Event = field(default_factory=asyncio.Event)
    port: int = 0
    http_port: int = 0
    requests: list[tuple[str, str, dict[str, str]]] = field(default_factory=list)
    bodies: list[bytes] = field(default_factory=list, repr=False)

    async def handle(self, request: web.Request) -> web.Response:
        if request.path == "/public/slow":
            self.slow_started.set()
            await self.slow_release.wait()
        headers = {k.lower(): v for k, v in request.headers.items()}
        self.requests.append((request.method, request.path_qs, headers))
        self.bodies.append(await request.read())
        return web.Response(text="upstream ok")


@asynccontextmanager
async def recording_upstream(cert_path: Path, key_path: Path) -> AsyncIterator[RecordingUpstream]:
    upstream = RecordingUpstream()
    app = web.Application()
    app.router.add_route("*", "/{tail:.*}", upstream.handle)
    runner = web.AppRunner(app)
    await runner.setup()
    https_site = web.TCPSite(runner, "127.0.0.1", 0, ssl_context=server_tls_context(cert_path, key_path))
    await https_site.start()
    upstream.port = one(runner.addresses)[1]
    http_site = web.TCPSite(runner, "127.0.0.1", 0)
    await http_site.start()
    upstream.http_port = one(address[1] for address in runner.addresses if address[1] != upstream.port)
    try:
        yield upstream
    finally:
        await runner.cleanup()


@dataclass
class AdmissionUpstream:
    port: int = 0
    accepts: int = 0
    committed: asyncio.Queue[set[UUID]] = field(default_factory=asyncio.Queue)


def _admission_ids(database_url: str, port: int, method: str) -> set[UUID]:
    with ExitStack() as stack:
        engine = create_engine(database_url)
        stack.callback(engine.dispose)
        with engine.connect() as connection:
            return set(
                connection.execute(
                    text("""
                    SELECT event_id FROM egress_decision
                    WHERE subject_identity = :subject AND port = :port AND method = :method AND outcome = 'allow'
                """),
                    {"subject": SUBJECT_A, "port": port, "method": method},
                ).scalars()
            )


@asynccontextmanager
async def admission_upstream(database_url: str, method: str) -> AsyncIterator[AdmissionUpstream]:
    upstream = AdmissionUpstream()

    async def accept(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        upstream.accepts += 1
        try:
            # An independent PostgreSQL connection reads the ledger as soon as the upstream
            # receives the TCP connection, before it reads any request bytes.
            upstream.committed.put_nowait(await asyncio.to_thread(_admission_ids, database_url, upstream.port, method))
            async with asyncio.timeout(5):
                await reader.readuntil(b"\r\n\r\n")
                writer.write(b"HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
                await writer.drain()
        finally:
            writer.close()
            await writer.wait_closed()

    async with await asyncio.start_server(accept, "127.0.0.1", 0) as server:
        upstream.port = server.sockets[0].getsockname()[1]
        yield upstream


@contextmanager
def block_history_writes(database_url: str) -> Iterator[None]:
    # SHARE lets a second session still read committed rows, but blocks INSERT and DELETE.
    # Only the history database is affected; policy uses its own database and watches.
    with ExitStack() as stack:
        engine = create_engine(database_url)
        stack.callback(engine.dispose)
        with engine.begin() as connection:
            connection.execute(text("SET LOCAL lock_timeout = '5s'"))
            connection.execute(text("LOCK TABLE egress_decision IN SHARE MODE"))
            yield


@dataclass(frozen=True)
class SeededEnvironment:
    environment_uid: str
    pod_uid: str
    identity_uid: str
    # The runner's registration, accepted for its Pod.
    runner: Registration


def replica_settings(
    *,
    api_config: Path,
    policy: config_pb2.PolicyServicePeer,
    ca: tuple[Path, Path],
    svid_cert: tuple[Path, Path],
    svid_ca_file: Path,
    upstream_ca_file: Path | None = None,
) -> Settings:
    cert, key = ca
    return Settings(
        database_operation_timeout=Duration(seconds=2),
        pgcancel_worker_limit=32,
        database_pool=DatabasePool(max_open=2, max_idle=2),
        decision_watch_queues=DecisionWatchQueues(listener=2048, subscriber=16, window_subscriber=16),
        upstream_pools=UpstreamPools(
            max_cached_upstreams=256,
            max_idle_per_upstream=4,
            idle_timeout=Duration(seconds=90),
            tls_handshake_timeout=Duration(seconds=10),
        ),
        idle_timeout=Duration(seconds=120),
        read_header_timeout=Duration(seconds=30),
        postgres=Postgres(
            cancel_capacity=2000,
            cancel_workers=8,
            cancel_timeout=Duration(seconds=10),
            setup_timeout=Duration(seconds=30),
            drain_grace=Duration(seconds=3),
        ),
        rules_namespace=NAMESPACE,
        allowed_service_account_namespaces=[ENVIRONMENT_NAMESPACE],
        credentials_namespace=CREDENTIALS_NAMESPACE,
        kubeconfig=str(api_config),
        policy_service=policy,
        ca_cert=str(cert),
        ca_key=str(key),
        upstream_ca_file=None if upstream_ca_file is None else str(upstream_ca_file),
        forward=listener_pb2.Listener(
            listen_address="0.0.0.0:8888",
            tls=listener_pb2.TLS(cert_file=str(svid_cert[0]), key_file=str(svid_cert[1])),
            spiffe=listener_pb2.SpiffeAuth(ca_file=str(svid_ca_file)),
        ),
        exempt_networks=["127.0.0.0/8", "::1/128"],
    )


def _container_archive(files: dict[str, tuple[Path, int]]) -> bytes:
    """Build an in-memory tar containing files under one top-level directory."""
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode="w") as tar:
        directory = tarfile.TarInfo("agentplane-test-files")
        directory.type = tarfile.DIRTYPE
        directory.mode = 0o755
        tar.addfile(directory)
        for name, (path, mode) in files.items():
            content = path.read_bytes()
            entry = tarfile.TarInfo(f"agentplane-test-files/{name}")
            entry.size = len(content)
            entry.mode = mode
            tar.addfile(entry, io.BytesIO(content))
    return archive.getvalue()


def _container_exec(
    container: Any, command: list[str], *, user: str | None = None, environment: dict[str, str] | None = None
) -> tuple[int, str]:
    result = container.get_wrapped_container().exec_run(command, user=user, environment=environment)
    output = result.output
    if isinstance(output, tuple):
        output = b"".join(part for part in output if isinstance(part, bytes))
    if result.exit_code is None:
        raise RuntimeError("container command did not return an exit status")
    if isinstance(output, bytes):
        decoded = output.decode(errors="replace")
    elif isinstance(output, str):
        decoded = output
    else:
        decoded = repr(output)
    return int(result.exit_code), decoded


def _require_container_success(container: Any, command: list[str], *, user: str | None = None) -> str:
    code, output = _container_exec(container, command, user=user)
    if code != 0:
        raise RuntimeError(f"container command exited {code}: {output}")
    return output


def _upstream_sql(container: Any, *statements: str) -> str:
    # Separate -c arguments keep ALTER SYSTEM and CREATE DATABASE out of a transaction block.
    command = ["psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "postgres"]
    for statement in statements:
        command.extend(["-c", statement])
    return _require_container_success(container, command, user="postgres")


def _configure_postgres_tls(container: Any, ca: CertificateAuthority, directory: Path) -> None:
    directory.mkdir()
    certificate, key = issue_leaf(ca, "localhost", directory)
    wrapped = container.get_wrapped_container()
    assert wrapped.put_archive(
        "/tmp", _container_archive({"server.crt": (certificate, 0o644), "server.key": (key, 0o600)})
    )
    _require_container_success(
        container, ["chown", "-R", "postgres:postgres", "/tmp/agentplane-test-files"], user="root"
    )
    _upstream_sql(
        container,
        "ALTER SYSTEM SET ssl = 'on'",
        "ALTER SYSTEM SET ssl_cert_file = '/tmp/agentplane-test-files/server.crt'",
        "ALTER SYSTEM SET ssl_key_file = '/tmp/agentplane-test-files/server.key'",
    )
    wrapped.restart(timeout=30)
    deadline = time.monotonic() + 30
    while True:
        ready, _ = _container_exec(container, ["pg_isready", "-U", "postgres", "-d", "postgres"], user="postgres")
        if ready == 0:
            break
        if time.monotonic() >= deadline:
            raise RuntimeError("PostgreSQL did not become ready after the TLS restart")
        time.sleep(0.2)
    output = _upstream_sql(container, "SHOW ssl")
    if output.strip() != "on":
        raise RuntimeError("PostgreSQL did not enable TLS after restart")


@asynccontextmanager
async def postgres_tls_upstream(ca: CertificateAuthority, image: str, directory: Path) -> AsyncIterator[Any]:
    """A dedicated TLS server so enabling TLS cannot restart the history/policy fixture database."""
    container = await asyncio.to_thread(start_postgres_container, image)
    try:
        await asyncio.to_thread(_configure_postgres_tls, container, ca, directory)
        yield container
    finally:
        await asyncio.to_thread(container.stop)


def _container_network_gateway(container: Any) -> str:
    wrapped = container.get_wrapped_container()
    wrapped.reload()
    networks = wrapped.attrs.get("NetworkSettings", {}).get("Networks", {})
    gateways = [network.get("Gateway") for network in networks.values() if network.get("Gateway")]
    if not gateways:
        raise RuntimeError(f"PostgreSQL psql container has no Docker network gateway; networks={list(networks)}")
    gateway = gateways[0]
    if not isinstance(gateway, str):
        raise RuntimeError("PostgreSQL psql container has a non-string Docker network gateway")
    return gateway


def _query_identity(container: Any, conninfo: str, password: str) -> tuple[int, str]:
    query = "SELECT current_user || '|' || current_database()"
    return _container_exec(
        container,
        ["psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", conninfo, "-c", query],
        user="postgres",
        environment={"PGPASSWORD": password},
    )


async def _cancel_psql_with_sigint(
    client_container: Any, upstream_container: Any, conninfo: str, password: str, role: str, database: str
) -> tuple[int, str]:
    """Wait for a real psql pg_sleep query, send it SIGINT, and collect PostgreSQL's response."""
    token = uuid4().hex[:8]
    pid_file = f"/tmp/agentplane-psql-{token}.pid"
    command = [
        "sh",
        "-c",
        'echo "$$" > "$1"; shift; exec "$@"',
        "agentplane-psql",
        pid_file,
        "psql",
        "-XAt",
        "-v",
        "ON_ERROR_STOP=1",
        conninfo,
        "-c",
        "SELECT pg_sleep(30)",
    ]
    running = asyncio.create_task(
        asyncio.to_thread(
            _container_exec, client_container, command, user="postgres", environment={"PGPASSWORD": password}
        )
    )
    active_query = (
        "SELECT 1 FROM pg_stat_activity "
        f"WHERE datname = '{database}' AND usename = '{role}' "
        "AND query = 'SELECT pg_sleep(30)' AND state = 'active'"
    )
    try:
        async with asyncio.timeout(15):
            while not running.done():
                output = await asyncio.to_thread(_upstream_sql, upstream_container, active_query)
                if output.strip() == "1":
                    break
                await asyncio.sleep(0.1)
            else:
                raise RuntimeError(f"psql exited before pg_sleep became active: {await running}")

        await asyncio.to_thread(
            _require_container_success,
            client_container,
            ["sh", "-c", 'kill -INT "$(cat "$1")"', "agentplane-psql", pid_file],
            user="postgres",
        )
        return await asyncio.wait_for(asyncio.shield(running), 15)
    finally:
        await asyncio.to_thread(_container_exec, client_container, ["rm", "-f", pid_file], user="postgres")


_CONTRACT_CREDENTIAL = "transport-contract"
_CONTRACT_PATH = "/google.devtools.build.v1.PublishBuildEvent/PublishBuildToolEventStream"
BINDING = f"{ENVIRONMENT_A}-{_CONTRACT_CREDENTIAL}"


async def seed(server: KubernetesApiServer, policy: PolicyController, *, vmi_only: bool = False) -> SeededEnvironment:
    """Workload A's bound Environment and destination tokens. A is bound to a policy that
    substitutes the contract credential on the contract paths and admits `/public/**` as is. Both
    Identities are created through `policy`, whose start created `NAMESPACE`."""
    core = k8s_client.CoreV1Api(server.api)
    for namespace in (ENVIRONMENT_NAMESPACE, CREDENTIALS_NAMESPACE):
        await core.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace)))
    await core.create_namespaced_service_account(
        ENVIRONMENT_NAMESPACE, k8s_client.V1ServiceAccount(metadata=k8s_client.V1ObjectMeta(name=ENVIRONMENT_A))
    )
    await core.create_namespaced_service_account(
        ENVIRONMENT_NAMESPACE, k8s_client.V1ServiceAccount(metadata=k8s_client.V1ObjectMeta(name=ENVIRONMENT_B))
    )
    await core.create_namespaced_secret(
        CREDENTIALS_NAMESPACE,
        k8s_client.V1Secret(
            metadata=k8s_client.V1ObjectMeta(name=_CONTRACT_CREDENTIAL), string_data={"key": "contract-secret"}
        ),
    )
    identities = {
        name: await policy.create_identity(name=name, description=f"Environment {name} test Identity")
        for name in (SUBJECT_A, SUBJECT_B)
    }
    async with policy.client(POLICY_MANAGER_URI) as manager:
        credential = await manager.create_egress_credential(
            _CONTRACT_CREDENTIAL,
            {
                "source": {"secretRef": {"name": _CONTRACT_CREDENTIAL, "key": "key"}},
                "description": "a test credential",
                "targets": [{"header": "x-buildbuddy-api-key", "method": "wholeValue"}],
            },
        )
        await manager.create_policy_set(
            _CONTRACT_CREDENTIAL,
            {
                "grants": [
                    {
                        "http": {
                            "hosts": [UPSTREAM_HOST],
                            "paths": ["/contract", "/contract-sse", "/contract-ws", _CONTRACT_PATH],
                            "credentialRef": {"uid": credential.identity.uid},
                        }
                    },
                    {"http": {"hosts": [UPSTREAM_HOST], "paths": ["/public/**"]}},
                ]
            },
        )
        await manager.create_policy_binding(
            BINDING, {"subject": {"identity": {"name": SUBJECT_A}}, "policySetRefs": [{"name": _CONTRACT_CREDENTIAL}]}
        )
        await manager.create_policy_set(
            "environment-b-private-policy",
            {"grants": [{"http": {"hosts": [UPSTREAM_HOST], "paths": ["/private-b-only"]}}]},
        )
        await manager.create_policy_binding(
            BINDING_B,
            {"subject": {"identity": {"name": SUBJECT_B}}, "policySetRefs": [{"name": "environment-b-private-policy"}]},
        )
    identity_uid = identities[SUBJECT_A].identity.uid
    site = await controller_site(server, policy, ENVIRONMENT_NAMESPACE)
    if vmi_only:
        return await seed_vmi(server, policy, identity_uid)
    environment = await site.create(ENVIRONMENT_A, identity_uid)
    pod_uid, credential_id = await site.run_pod(environment)
    async with policy.client(ENVIRONMENT_CONTROLLER_URI) as registrations:
        current = await registrations.inspect_workload_registration(site.owner(environment))
        assert current is not None
        assert current.credential_id == credential_id
    runner = Registration(
        current.record_uid, credential_id, workload_uri(ENVIRONMENT_NAMESPACE, ENVIRONMENT_A, credential_id)
    )
    return SeededEnvironment(environment_uid=environment.uid, pod_uid=pod_uid, identity_uid=identity_uid, runner=runner)


async def seed_vmi(server: KubernetesApiServer, policy: PolicyController, identity_uid: str) -> SeededEnvironment:
    site = await controller_site(server, policy, ENVIRONMENT_NAMESPACE)
    # envtest has no KubeVirt. Exercise the interval after VMI binding and before launcher Pod discovery.
    template = env_pb.CreateEnvironmentTemplateRequest(name="vm")
    template.spec.update(
        {
            "vm": {
                "template": {
                    "spec": {
                        "domain": {"devices": {"disks": [{"name": "root"}]}},
                        "volumes": [{"name": "root", "containerDisk": {"image": "example.invalid/guest:v1"}}],
                    }
                }
            },
            "stateVolume": {
                "name": "state",
                "layout": {"type": "DirectoryTree"},
                "claim": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "1Gi"}}},
            },
        }
    )
    await site.service.CreateEnvironmentTemplate(template, timeout=10)
    environment = await site.service.CreateEnvironment(
        env_pb.CreateEnvironmentRequest(name=ENVIRONMENT_A, template=template.name, acting_identity_uid=identity_uid),
        timeout=10,
    )
    owner = policy_service_pb2.WorkloadRegistrationOwner(
        namespace=ENVIRONMENT_NAMESPACE,
        name=ENVIRONMENT_A,
        environment_uid=environment.uid,
        subject=Identity(name=SUBJECT_A, uid=identity_uid),
    )
    unbound = await request_registration(
        policy, server, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=owner)
    )
    bound = await request_registration(
        policy,
        server,
        policy_service_pb2.EnsureWorkloadRegistrationRequest(
            owner=owner, vmi_uid=str(uuid4()), expected_credential_id=unbound.credential_id
        ),
    )
    return SeededEnvironment(environment_uid=environment.uid, pod_uid="", identity_uid=identity_uid, runner=bound)


def environment_a_owner(environment_uid: str, identity_uid: str) -> policy_service_pb2.WorkloadRegistrationOwner:
    return policy_service_pb2.WorkloadRegistrationOwner(
        namespace=ENVIRONMENT_NAMESPACE,
        name=ENVIRONMENT_A,
        environment_uid=environment_uid,
        subject=Identity(name=SUBJECT_A, uid=identity_uid),
    )


async def register_runner(
    server: KubernetesApiServer,
    policy: PolicyController,
    owner: policy_service_pb2.WorkloadRegistrationOwner,
    pod_uid: str,
) -> Registration:
    """Register a fresh credential for `owner`'s runner and bind it to Pod `pod_uid`, as the Environment Controller does
    for each Pod it starts."""
    unbound = await request_registration(
        policy, server, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=owner)
    )
    return await request_registration(
        policy,
        server,
        policy_service_pb2.EnsureWorkloadRegistrationRequest(
            owner=owner, pod_uid=pod_uid, pod_name=owner.name, expected_credential_id=unbound.credential_id
        ),
    )


async def revoke_binding(policy: PolicyController) -> None:
    async with policy.client(POLICY_MANAGER_URI) as manager:
        if (binding := await manager.get_policy_binding(BINDING)) is not None:
            await manager.delete_policy_binding(record_uid=binding.identity.uid)


@dataclass(frozen=True)
class Egress:
    """The running proxy and the scripted world around it."""

    replica: GoReplica
    client_tls: ssl.SSLContext
    client_certificate: tuple[Path, Path]
    api: KubernetesApiServer
    policy: PolicyController
    interception_ca: CertificateAuthority
    upstream_ca: CertificateAuthority
    runtime_ca: CertificateAuthority
    runtime_ca_file: Path
    upstream: RecordingUpstream
    opaque_upstream: AdmissionUpstream
    environment_uid: str
    pod_uid: str
    identity_uid: str
    runner: Registration
    tmp_path: Path
    database_url: str

    @property
    def runner_owner(self) -> policy_service_pb2.WorkloadRegistrationOwner:
        return environment_a_owner(self.environment_uid, self.identity_uid)

    @property
    def proxy_listener(self) -> Listener:
        return self.replica.proxy_listener

    @property
    def svid_url(self) -> str:
        return f"https://localhost:{self.proxy_listener.port}"

    def url(self, path: str) -> str:
        return f"https://{UPSTREAM_HOST}:{self.upstream.port}{path}"


@pytest.fixture
async def egress(
    request: pytest.FixtureRequest,
    tmp_path: Path,
    history_db_url: str,
    postgres_admin_url: str,
    database_names: DatabaseNames,
) -> AsyncIterator[Egress]:
    vmi_only = getattr(request, "param", None) == "vmi-only"
    interception_ca = make_ca("agentplane-egress-test-interception")
    upstream_ca = make_ca("agentplane-egress-test-upstream")
    runtime_ca = make_ca("agentplane-egress-test-runtime")
    async with (
        kubernetes_apiserver() as api,
        egress_policy_controller(
            api,
            NAMESPACE,
            tmp_path / "policy-controller",
            workload_namespace=ENVIRONMENT_NAMESPACE,
            reconcile=not vmi_only,
            postgres_admin_url=postgres_admin_url,
            database_names=database_names,
        ) as policy,
        recording_upstream(*issue_leaf(upstream_ca, UPSTREAM_HOST, tmp_path)) as upstream,
        admission_upstream(history_db_url, "CONNECT") as opaque_upstream,
    ):
        seeded = await seed(api, policy, vmi_only=vmi_only)
        svid_server_directory = tmp_path / "svid-server"
        svid_server_directory.mkdir()
        svid_server = issue_workload_leaf(runtime_ca, EGRESS_PROXY_URI, svid_server_directory, dns_name="localhost")
        client_directory = tmp_path / "runner-client"
        client_directory.mkdir()
        client_certificate = issue_workload_leaf(runtime_ca, seeded.runner.uri, client_directory)
        client_tls = ssl.create_default_context(cadata=(runtime_ca.cert_pem + interception_ca.cert_pem).decode())
        client_tls.load_cert_chain(*(str(path) for path in client_certificate))
        runtime_ca_file = write_ca(runtime_ca, tmp_path, "runtime")[0]
        settings = replica_settings(
            api_config=api.kubeconfig,
            policy=policy.peer(EGRESS_PROXY_URI),
            ca=write_ca(interception_ca, tmp_path, "interception"),
            upstream_ca_file=write_ca(upstream_ca, tmp_path, "upstream")[0],
            svid_cert=svid_server,
            svid_ca_file=runtime_ca_file,
        )
        settings.tls_passthrough_targets[:] = [f"{UPSTREAM_HOST}:{opaque_upstream.port}"]
        async with go_replica(settings, database_url=history_db_url, directory=tmp_path, tunnel_rules=True) as running:
            yield Egress(
                replica=running,
                client_tls=client_tls,
                client_certificate=client_certificate,
                api=api,
                policy=policy,
                interception_ca=interception_ca,
                upstream_ca=upstream_ca,
                runtime_ca=runtime_ca,
                runtime_ca_file=runtime_ca_file,
                upstream=upstream,
                opaque_upstream=opaque_upstream,
                environment_uid=seeded.environment_uid,
                pod_uid=seeded.pod_uid,
                identity_uid=seeded.identity_uid,
                runner=seeded.runner,
                tmp_path=tmp_path,
                database_url=history_db_url,
            )


def issue_runner_svid(egress: Egress, directory: Path, *, valid_for: datetime.timedelta) -> tuple[Path, Path]:
    directory.mkdir()
    return issue_workload_leaf(
        egress.runtime_ca, egress.runner.uri, directory, dns_name="localhost", valid_for=valid_for
    )


async def rotate_runner_credential(egress: Egress) -> None:
    """Issue the runner a fresh credential ID for the same Pod: its binding is cleared, then bound again."""
    await register_runner(egress.api, egress.policy, egress.runner_owner, egress.pod_uid)


def proxy_svid_client_context(egress: Egress, certificate: tuple[Path, Path]) -> ssl.SSLContext:
    context = ssl.create_default_context(cadata=(egress.runtime_ca.cert_pem + egress.interception_ca.cert_pem).decode())
    context.load_cert_chain(*(str(path) for path in certificate))
    return context


async def svid_request(
    client: aiohttp.ClientSession,
    egress: Egress,
    proxy_tls: ssl.SSLContext,
    path: str,
    *,
    headers: dict[str, str] | None = None,
    target_url: str | None = None,
) -> tuple[int, dict[str, str]]:
    request_options: dict[str, Any] = {"proxy": egress.svid_url, "ssl": proxy_tls, "headers": headers or {}}
    url = target_url or f"http://{UPSTREAM_HOST}:{egress.upstream.http_port}{path}"
    async with client.get(url, **request_options) as response:
        await response.read()
        return response.status, {name.lower(): value for name, value in response.headers.items()}


def rules_credentials(egress: Egress, certificate: tuple[Path, Path]) -> grpc.ChannelCredentials:
    return grpc.ssl_channel_credentials(
        root_certificates=egress.runtime_ca.cert_pem,
        private_key=certificate[1].read_bytes(),
        certificate_chain=certificate[0].read_bytes(),
    )


async def test_postgres_uses_secret_for_the_matching_role_and_database_through_sidecar(
    egress: Egress, postgres_container: Any, postgres_image: str
) -> None:
    credential_name = f"pg-password-{uuid4().hex[:8]}"
    role = f"pgrole_{uuid4().hex[:8]}"
    database = f"pgdb_{uuid4().hex[:8]}"
    actual_password = f"pg-secret-{uuid4().hex}"
    policy_set = f"pg-policy-{uuid4().hex[:8]}"
    binding = f"pg-binding-{uuid4().hex[:8]}"
    placeholder = placeholder_of(credential_name)
    assert placeholder != actual_password

    async with postgres_tls_upstream(
        egress.upstream_ca, postgres_image, egress.tmp_path / "postgres-upstream-tls"
    ) as upstream:
        await asyncio.to_thread(
            _upstream_sql,
            upstream,
            f"CREATE ROLE {role} LOGIN PASSWORD '{actual_password}'",
            f"CREATE DATABASE {database} OWNER {role}",
        )

        core = k8s_client.CoreV1Api(egress.api.api)
        await core.create_namespaced_secret(
            CREDENTIALS_NAMESPACE,
            k8s_client.V1Secret(
                metadata=k8s_client.V1ObjectMeta(name=credential_name), string_data={"password": actual_password}
            ),
        )
        async with egress.policy.client(POLICY_MANAGER_URI) as manager:
            credential = await manager.create_egress_credential(
                credential_name,
                {
                    "source": {"secretRef": {"name": credential_name, "key": "password"}},
                    "description": "test PostgreSQL password",
                    "targets": [{"method": "postgresPassword"}],
                },
            )

        upstream_host = upstream.get_container_host_ip()
        upstream_port = int(upstream.get_exposed_port(5432))
        async with tcp_forwarder(upstream_host, upstream_port, half_close=True) as forwarder:
            local_upstream_port = urlsplit(forwarder.url).port
            assert local_upstream_port is not None
            async with egress.policy.client(POLICY_MANAGER_URI) as manager:
                await manager.create_policy_set(
                    policy_set,
                    {
                        "grants": [
                            {
                                "postgres": {
                                    "credentialRef": {"uid": credential.identity.uid},
                                    "endpoint": {
                                        "host": UPSTREAM_HOST,
                                        "port": local_upstream_port,
                                        "databases": [database],
                                        "username": role,
                                    },
                                }
                            }
                        ]
                    },
                )
                await manager.create_policy_binding(
                    binding, {"subject": {"identity": {"name": SUBJECT_A}}, "policySetRefs": [{"name": policy_set}]}
                )

            client_ca = write_ca(egress.interception_ca, egress.tmp_path, "postgres-client")[0]
            assert postgres_container.get_wrapped_container().put_archive(
                "/tmp", _container_archive({"interception-ca.crt": (client_ca, 0o644)})
            )
            runner_ip = _container_network_gateway(postgres_container)
            async with sidecar_process(
                proxy=sidecar_proxy(
                    f"{egress.proxy_listener.host}:{egress.proxy_listener.port}",
                    ca_file=egress.runtime_ca_file,
                    certificate=egress.client_certificate,
                ),
                postgres_listener_host="0.0.0.0",
            ) as sidecar:

                def conninfo(*, username: str = role, dbname: str = database) -> str:
                    return (
                        f"host={UPSTREAM_HOST} hostaddr={runner_ip} port={sidecar.postgres_listener.port} "
                        f"dbname={dbname} user={username} sslmode=verify-full "
                        "sslrootcert=/tmp/agentplane-test-files/interception-ca.crt connect_timeout=5"
                    )

                async for attempt in exception_attempts(timeout=20, interval=0.25):
                    with attempt:
                        code, output = await asyncio.to_thread(
                            _query_identity, postgres_container, conninfo(), placeholder
                        )
                        assert code == 0, output
                        assert output.strip() == f"{role}|{database}"

                for requested_user, requested_db, password, expected_error in (
                    ("wrong_role", database, placeholder, "Agentplane egress denied: no-rule"),
                    (role, "wrong_database", placeholder, "Agentplane egress denied: no-rule"),
                    (role, database, actual_password, "password authentication failed"),
                ):
                    code, output = await asyncio.to_thread(
                        _query_identity,
                        postgres_container,
                        conninfo(username=requested_user, dbname=requested_db),
                        password,
                    )
                    assert code != 0, output
                    assert expected_error in output

                code, output = await _cancel_psql_with_sigint(
                    postgres_container, upstream, conninfo(), placeholder, role, database
                )
                assert code != 0, output
                assert "canceling statement due to user request" in output


async def test_rules_grpc_resolves_its_own_svid_and_returns_the_credential_description(egress: Egress) -> None:
    async with grpc.aio.secure_channel(
        f"localhost:{egress.replica.admin_listener.port}", rules_credentials(egress, egress.client_certificate)
    ) as channel:
        client = egress_rules_pb2_grpc.EgressRulesServiceStub(channel)
        request = egress_rules_pb2.GetRulesRequest()
        response = await client.GetRules(
            request, metadata=(("x-agentplane-subject", f"{ENVIRONMENT_NAMESPACE}/{ENVIRONMENT_B}"),), timeout=5
        )
        assert response.identity.name == SUBJECT_A
        assert not response.HasField("subject")
        credentials = [
            rule.credential for policy in response.policies for rule in policy.rules if rule.HasField("credential")
        ]
        contract = one(credential for credential in credentials if credential.name == _CONTRACT_CREDENTIAL)
        assert contract.description == "a test credential"
        assert contract.placeholder == placeholder_of(_CONTRACT_CREDENTIAL)
        with pytest.raises(grpc.aio.AioRpcError) as failure:
            await client.GetRules(request, metadata=(("authorization", "Bearer forged"),), timeout=5)
        assert failure.value.code() == grpc.StatusCode.UNAUTHENTICATED
        await rotate_runner_credential(egress)
        with pytest.raises(grpc.aio.AioRpcError) as failure:
            await client.GetRules(request, timeout=5)
        assert failure.value.code() == grpc.StatusCode.UNAUTHENTICATED
    assert not egress.upstream.requests


async def test_rules_grpc_sidecar_presents_its_svid_and_discards_caller_credentials(egress: Egress) -> None:
    caller_token = await egress.api.workload_token(
        ServiceAccountRef(namespace=ENVIRONMENT_NAMESPACE, name=ENVIRONMENT_B), ["ignored-caller-token"]
    )
    async with sidecar_process(
        proxy=sidecar_proxy(
            f"{egress.proxy_listener.host}:{egress.proxy_listener.port}",
            ca_file=egress.runtime_ca_file,
            certificate=egress.client_certificate,
        ),
        platform_routes={
            "rules": PlatformRoute(
                service_prefixes=["/agentplane.egress.EgressRulesService/"],
                upstream=f"localhost:{egress.replica.admin_listener.port}",
                transport=RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=EGRESS_PROXY_URI)),
            )
        },
    ) as sidecar:
        listener = sidecar.platform_route_listener
        async with grpc.aio.insecure_channel(f"{listener.host}:{listener.port}") as channel:
            response = await egress_rules_pb2_grpc.EgressRulesServiceStub(channel).GetRules(
                egress_rules_pb2.GetRulesRequest(),
                metadata=(
                    ("authorization", f"Bearer {caller_token}"),
                    ("proxy-authorization", f"Bearer {caller_token}"),
                    ("x-agentplane-subject", f"{ENVIRONMENT_NAMESPACE}/{ENVIRONMENT_B}"),
                ),
                timeout=5,
            )
            assert response.identity.name == SUBJECT_A
            assert not response.HasField("subject")
    assert not egress.upstream.requests


async def test_rules_grpc_refuses_forged_and_expired_clients(egress: Egress) -> None:
    uri = egress.runner.uri
    forged_directory = egress.tmp_path / "forged-rules-client"
    forged_directory.mkdir()
    forged = issue_workload_leaf(make_ca("untrusted-runner-ca"), uri, forged_directory)
    expired = issue_runner_svid(
        egress, egress.tmp_path / "expired-rules-client", valid_for=datetime.timedelta(milliseconds=100)
    )
    expires = x509.load_pem_x509_certificate(expired[0].read_bytes()).not_valid_after_utc
    remaining = expires - datetime.datetime.now(datetime.UTC)
    if remaining >= datetime.timedelta(0):
        await asyncio.sleep(remaining.total_seconds() + 0.01)
    for certificate in (forged, expired):
        async with grpc.aio.secure_channel(
            f"localhost:{egress.replica.admin_listener.port}", rules_credentials(egress, certificate)
        ) as channel:
            with pytest.raises(grpc.aio.AioRpcError) as failure:
                await egress_rules_pb2_grpc.EgressRulesServiceStub(channel).GetRules(
                    egress_rules_pb2.GetRulesRequest(), timeout=5
                )
            assert failure.value.code() == grpc.StatusCode.UNAVAILABLE
    assert not egress.upstream.requests


async def test_svid_listener_maps_live_environment_and_ignores_forged_subject_header(egress: Egress) -> None:
    async with aiohttp.ClientSession() as client:
        status, _ = await svid_request(client, egress, egress.client_tls, "/public/svid")
        assert status == 200
        status, headers = await svid_request(
            client,
            egress,
            egress.client_tls,
            "/private-b-only",
            headers={"X-Agentplane-Subject": f"{ENVIRONMENT_NAMESPACE}/{ENVIRONMENT_B}"},
        )
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "no-rule"
    assert [path for _, path, _ in egress.upstream.requests] == ["/public/svid"]


@pytest.mark.parametrize("revocation", ["cleared", "rotated"])
async def test_svid_listener_rejects_a_revoked_runner_credential(egress: Egress, revocation: str) -> None:
    if revocation == "rotated":
        await rotate_runner_credential(egress)
    else:
        # The owner clearing its binding revokes the credential.
        await request_registration(
            egress.policy, egress.api, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=egress.runner_owner)
        )
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, egress.client_tls, "/public/revoked")
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"
    assert not egress.upstream.requests


async def test_svid_listener_rejects_removed_and_replaced_environment_credentials(egress: Egress) -> None:
    """The old certificate loses access when its registration is revoked, even across name reuse."""
    site = await controller_site(egress.api, egress.policy, ENVIRONMENT_NAMESPACE)
    target = env_pb.CreateEnvironmentResponse(name=ENVIRONMENT_A, uid=egress.environment_uid)
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, egress.client_tls, "/public/running")
    assert status == 200, headers

    await site.remove(target)
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, egress.client_tls, "/public/removed")
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"

    replacement = await site.create(ENVIRONMENT_A, egress.identity_uid)
    assert replacement.uid != egress.environment_uid
    await site.run_pod(replacement)
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, egress.client_tls, "/public/replaced")
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"
    assert [path for _, path, _ in egress.upstream.requests] == ["/public/running"]


async def test_untrusted_workload_token_header_is_not_forwarded(egress: Egress) -> None:
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(
            client,
            egress,
            egress.client_tls,
            "/public/untrusted-header",
            headers={"X-Agentplane-Workload-Token": "attacker-controlled token"},
        )
    assert status == 200, headers
    assert len(egress.upstream.requests) == 1
    _, path, forwarded_headers = egress.upstream.requests[0]
    assert path == "/public/untrusted-header"
    assert "x-agentplane-workload-token" not in forwarded_headers


STANDING_REGISTRATION = "standing-a"


async def test_a_standing_registration_authenticates_its_subject_without_a_pod(egress: Egress) -> None:
    """A registration with no owner and no binding proves its subject alone: it reaches that subject's rules,
    no forwarded Pod token binds to it, and revoking the registration revokes it."""
    owner = policy_service_pb2.StandingWorkloadRegistration(
        namespace=ENVIRONMENT_NAMESPACE, name=STANDING_REGISTRATION, declaration_uid=str(uuid4())
    )
    standing = await request_standing_registration(egress.policy, egress.api, owner, identity_name=SUBJECT_A)
    directory = egress.tmp_path / "standing-client"
    directory.mkdir()
    proxy_tls = proxy_svid_client_context(
        egress, issue_workload_leaf(egress.runtime_ca, standing.uri, directory, dns_name="localhost")
    )
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, proxy_tls, "/public/standing")
        assert status == 200, headers
        status, headers = await svid_request(
            client,
            egress,
            proxy_tls,
            "/public/standing-with-untrusted-token",
            headers={"X-Agentplane-Workload-Token": "attacker-controlled token"},
        )
        assert status == 200, headers
        assert "x-agentplane-workload-token" not in egress.upstream.requests[-1][2]

        async with egress.policy.client(POLICY_MANAGER_URI) as provider:
            await provider.revoke_standing_registration(owner, record_uid=standing.record_uid)
        status, headers = await svid_request(client, egress, proxy_tls, "/public/pruned")
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"
    assert [path for _, path, _ in egress.upstream.requests] == [
        "/public/standing",
        "/public/standing-with-untrusted-token",
    ]
    # Both authenticated decisions name the subject and no Pod.
    async for attempt in exception_attempts(timeout=10, interval=0.05):
        with attempt:
            assert await asyncio.to_thread(_source_pod_uids, egress.database_url, SUBJECT_A) == [None, None]


@pytest.mark.parametrize("egress", ["vmi-only"], indirect=True)
async def test_a_bound_registration_still_needs_its_pod(egress: Egress) -> None:
    """A bound incarnation authenticates only once its owner has named the Pod it runs in: a VM's registration
    accepted for its VMI before its launcher Pod is named proves no Pod."""
    async with aiohttp.ClientSession() as client:
        status, headers = await svid_request(client, egress, egress.client_tls, "/public/no-pod")
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"
    assert not egress.upstream.requests


async def test_svid_certificate_expiry_denies_requests_inside_an_open_connect_tunnel(egress: Egress) -> None:
    certificate = issue_runner_svid(egress, egress.tmp_path / "svid-client", valid_for=datetime.timedelta(seconds=3))
    proxy_tls = proxy_svid_client_context(egress, certificate)
    expires = x509.load_pem_x509_certificate(certificate[0].read_bytes()).not_valid_after_utc
    async with aiohttp.ClientSession(connector=aiohttp.TCPConnector(limit=1)) as client:
        status, _ = await svid_request(
            client, egress, proxy_tls, "/public/before-expiry", target_url=egress.url("/public/before-expiry")
        )
        assert status == 200
        remaining = expires - datetime.datetime.now(datetime.UTC)
        if remaining >= datetime.timedelta(0):
            await asyncio.sleep(remaining.total_seconds() + 0.01)
        status, headers = await svid_request(
            client, egress, proxy_tls, "/public/after-expiry", target_url=egress.url("/public/after-expiry")
        )
    assert status == 403, headers
    assert json.loads(headers["x-agentplane-egress"])["reason"] == "token-rejected"
    assert [path for _, path, _ in egress.upstream.requests] == ["/public/before-expiry"]


@asynccontextmanager
async def recording_grpc_upstream(
    keypair: tuple[bytes, bytes] | None, *, finished: asyncio.Event
) -> AsyncIterator[tuple[int, asyncio.Queue[tuple[tuple[str, str], ...]]]]:
    """A gRPC server recording the metadata of a bidirectional call: TLS with a keypair, else plaintext."""
    requests: asyncio.Queue[tuple[tuple[str, str], ...]] = asyncio.Queue()

    async def stream(request_iterator: AsyncIterator[bytes], context: grpc.aio.ServicerContext) -> AsyncIterator[bytes]:
        metadata = context.invocation_metadata() or ()
        await requests.put(tuple((str(item[0]), str(item[1])) for item in metadata))
        try:
            async for request in request_iterator:
                yield b"upstream:" + request
            context.set_trailing_metadata((("buildbuddy-test-trailer", "ok"),))
        finally:
            finished.set()

    server = grpc.aio.server()
    server.add_generic_rpc_handlers(
        (
            grpc.method_handlers_generic_handler(
                "google.devtools.build.v1.PublishBuildEvent",
                {
                    "PublishBuildToolEventStream": grpc.stream_stream_rpc_method_handler(
                        stream, request_deserializer=lambda value: value, response_serializer=lambda value: value
                    )
                },
            ),
        )
    )
    port = (
        server.add_insecure_port("127.0.0.1:0")
        if keypair is None
        else server.add_secure_port("127.0.0.1:0", grpc.ssl_server_credentials([(keypair[1], keypair[0])]))
    )
    await server.start()
    try:
        yield port, requests
    finally:
        await server.stop(grace=None)


def read_keypair(cert_path: Path, key_path: Path) -> tuple[bytes, bytes]:
    return cert_path.read_bytes(), key_path.read_bytes()


async def test_health_reports_ready_only_once_the_tunnel_accepts(egress: Egress) -> None:
    """Readiness gates every Service this Pod backs, and the tunnel is the one that carries traffic."""
    _, writer = await asyncio.open_connection("localhost", egress.proxy_listener.port, ssl=egress.client_tls)
    writer.close()
    await writer.wait_closed()


@asynccontextmanager
async def proxy_stream(egress: Egress) -> AsyncIterator[tuple[asyncio.StreamReader, asyncio.StreamWriter]]:
    reader, writer = await asyncio.open_connection("localhost", egress.proxy_listener.port, ssl=egress.client_tls)
    try:
        yield reader, writer
    finally:
        writer.close()
        await writer.wait_closed()


async def send_http(
    stream: tuple[asyncio.StreamReader, asyncio.StreamWriter], method: str, target: str, authority: str
) -> bytes:
    reader, writer = stream
    async with asyncio.timeout(8):
        writer.write(f"{method} {target} HTTP/1.1\r\nHost: {authority}\r\n\r\n".encode())
        await writer.drain()
        response = await reader.readuntil(b"\r\n\r\n")
        headers = http.client.parse_headers(io.BytesIO(response.split(b"\r\n", 1)[1]))
        length = int(headers.get("Content-Length", "0"))
        return response + await reader.readexactly(length)


async def test_admission_waits_for_history_commit_and_recovers_in_place(egress: Egress) -> None:
    opaque = egress.opaque_upstream
    opaque_authority = f"{UPSTREAM_HOST}:{opaque.port}"
    async with admission_upstream(egress.database_url, "GET") as http, proxy_stream(egress) as inner:
        authority = f"{UPSTREAM_HOST}:{http.port}"
        path = "/public/commit-check"

        async def request(method: str, target: str, host: str) -> bytes:
            async with proxy_stream(egress) as stream:
                return await send_http(stream, method, target, host)

        async def connect_opaque() -> None:
            async with proxy_stream(egress) as stream:
                assert (await send_http(stream, "CONNECT", opaque_authority, opaque_authority)).startswith(
                    b"HTTP/1.1 200 "
                )
                assert (await send_http(stream, "GET", path, opaque_authority)).startswith(b"HTTP/1.1 204 ")

        assert (await request("GET", f"http://{authority}{path}", authority)).startswith(b"HTTP/1.1 204 ")
        http_before = http.committed.get_nowait()
        assert len(http_before) == 1
        assert (await send_http(inner, "CONNECT", authority, authority)).startswith(b"HTTP/1.1 200 ")
        assert len(await asyncio.to_thread(_admission_ids, egress.database_url, http.port, "CONNECT")) == 1
        await connect_opaque()
        opaque_before = opaque.committed.get_nowait()
        assert len(opaque_before) == 1

        with block_history_writes(egress.database_url):
            # Exercise a new request on a preexisting CONNECT as well as new connections.
            for response in await asyncio.gather(
                request("GET", f"http://{authority}{path}", authority),
                request("CONNECT", opaque_authority, opaque_authority),
                request("CONNECT", authority, authority),
                send_http(inner, "GET", path, authority),
            ):
                assert response.startswith(b"HTTP/1.1 502 ")
                assert b'"reason":"unavailable"' in response.lower()
            await egress.replica.process.health(serving=False)
            assert (http.accepts, opaque.accepts) == (1, 1)
            # A true policy refusal still gets its original status while history is unavailable.
            assert (await request("GET", f"http://{authority}/not-admitted", authority)).startswith(b"HTTP/1.1 403 ")

        # Recovery must not depend on a request reaching an unready Kubernetes endpoint.
        await egress.replica.process.health(serving=True)
        assert (await request("GET", f"http://{authority}{path}", authority)).startswith(b"HTTP/1.1 204 ")
        http_after = http.committed.get_nowait()
        assert http_before < http_after
        assert len(http_after) == 2
        assert (await send_http(inner, "GET", path, authority)).startswith(b"HTTP/1.1 204 ")
        inner_after = http.committed.get_nowait()
        assert http_after < inner_after
        assert len(inner_after) == 3
        await connect_opaque()
        opaque_after = opaque.committed.get_nowait()
        assert opaque_before < opaque_after
        assert len(opaque_after) == 2


# SQLAlchemy loads this URL dialect dynamically.
# gazelle:include_dep @pypi//psycopg
_SUBJECT_DECISIONS = text("""
SELECT producer_id, connection_id, reason FROM egress_decision
WHERE subject_identity = :name
""")


_SUBJECT_SOURCE_PODS = text("""
SELECT source_pod_uid FROM egress_decision
WHERE subject_identity = :name
""")

_UNAVAILABLE_DECISIONS = text("""
SELECT count(*) FROM egress_decision
WHERE reason = 'unavailable' AND host = :host AND method = :method
""")


def _source_pod_uids(database_url: str, subject: str) -> list[str | None]:
    """The source Pod UIDs the subject's decisions recorded in the shared history."""
    with ExitStack() as stack:
        engine = create_engine(database_url)
        stack.callback(engine.dispose)
        with engine.connect() as connection:
            return [row.source_pod_uid for row in connection.execute(_SUBJECT_SOURCE_PODS, {"name": subject})]


def _decisions_of(database_url: str, subject: str) -> list[tuple[UUID, str, str | None]]:
    """The producer, connection and refusal reason of every decision the subject has in the shared history."""
    with ExitStack() as stack:
        engine = create_engine(database_url)
        stack.callback(engine.dispose)
        with engine.connect() as connection:
            return [
                (row.producer_id, row.connection_id, row.reason)
                for row in connection.execute(_SUBJECT_DECISIONS, {"name": subject})
            ]


def _unavailable_decisions(database_url: str, *, host: str, method: str) -> int:
    """Unavailable refusals of the host and method, whether or not they name a subject."""
    with ExitStack() as stack:
        engine = create_engine(database_url)
        stack.callback(engine.dispose)
        with engine.connect() as connection:
            result = connection.execute(_UNAVAILABLE_DECISIONS, {"host": host, "method": method}).scalar_one()
            return int(result)


@dataclass
class SeverableProxy:
    """A TCP pass-through to an API server, whose open connections a test can cut as a dropped network path does."""

    url: str
    open: set[asyncio.StreamWriter] = field(default_factory=set)

    def sever(self) -> None:
        """Cuts every open connection; new ones are still accepted."""
        for writer in self.open:
            writer.transport.abort()
        self.open.clear()


async def _pipe(reader: asyncio.StreamReader, writer: asyncio.StreamWriter, *, half_close: bool) -> None:
    try:
        while data := await reader.read(65536):
            writer.write(data)
            await writer.drain()
        if half_close:
            writer.write_eof()
            return
    except OSError:
        pass
    writer.transport.abort()


@asynccontextmanager
async def tcp_forwarder(host: str, port: int, *, half_close: bool = False) -> AsyncIterator[SeverableProxy]:
    async def forward(client_reader: asyncio.StreamReader, client_writer: asyncio.StreamWriter) -> None:
        try:
            upstream_reader, upstream_writer = await asyncio.open_connection(host, port)
        except OSError:
            client_writer.transport.abort()
            return
        proxy.open |= {client_writer, upstream_writer}
        try:
            await asyncio.gather(
                _pipe(client_reader, upstream_writer, half_close=half_close),
                _pipe(upstream_reader, client_writer, half_close=half_close),
            )
        finally:
            for writer in (client_writer, upstream_writer):
                writer.close()
            proxy.open -= {client_writer, upstream_writer}

    server = await asyncio.start_server(forward, "127.0.0.1", 0)
    proxy = SeverableProxy(url=f"https://127.0.0.1:{server.sockets[0].getsockname()[1]}")
    try:
        yield proxy
    finally:
        proxy.sever()
        server.close()
        await server.wait_closed()


@asynccontextmanager
async def severable_proxy(kubeconfig: Path) -> AsyncIterator[SeverableProxy]:
    """A proxy in front of the API server in kubeconfig; TLS passes through untouched."""
    target = urlsplit(
        one(yaml.safe_load(await asyncio.to_thread(kubeconfig.read_text))["clusters"])["cluster"]["server"]
    )
    assert target.hostname is not None
    assert target.port is not None
    async with tcp_forwarder(target.hostname, target.port) as proxy:
        yield proxy


# The second replica reads as this user. Taking its grant in the Secrets namespace makes that replica's
# API server refuse its lists and watches there, so its view fails while it still reviews tokens.
_REPLICA_USER = "test-egress-replica"
_RBAC = "rbac.authorization.k8s.io"


async def grant_replica(server: KubernetesApiServer, namespace: str) -> None:
    await k8s_client.RbacAuthorizationV1Api(server.api).create_namespaced_role_binding(
        namespace,
        k8s_client.V1RoleBinding(
            metadata=k8s_client.V1ObjectMeta(name=_REPLICA_USER),
            role_ref=k8s_client.V1RoleRef(api_group=_RBAC, kind="ClusterRole", name=_REPLICA_USER),
            subjects=[k8s_client.RbacV1Subject(api_group=_RBAC, kind="User", name=_REPLICA_USER)],
        ),
    )


async def revocable_kubeconfig(server: KubernetesApiServer, path: Path, via: SeverableProxy) -> Path:
    """`server`'s kubeconfig acting as `_REPLICA_USER`, who may review tokens and read what the proxy reads, through `via`."""
    rbac = k8s_client.RbacAuthorizationV1Api(server.api)
    await rbac.create_cluster_role(
        k8s_client.V1ClusterRole(
            metadata=k8s_client.V1ObjectMeta(name=_REPLICA_USER),
            rules=[
                k8s_client.V1PolicyRule(api_groups=[""], resources=["secrets"], verbs=["get", "list", "watch"]),
                k8s_client.V1PolicyRule(api_groups=[""], resources=["serviceaccounts"], verbs=["get"]),
            ],
        )
    )
    await rbac.create_cluster_role_binding(
        k8s_client.V1ClusterRoleBinding(
            metadata=k8s_client.V1ObjectMeta(name=_REPLICA_USER),
            role_ref=k8s_client.V1RoleRef(api_group=_RBAC, kind="ClusterRole", name="system:auth-delegator"),
            subjects=[k8s_client.RbacV1Subject(api_group=_RBAC, kind="User", name=_REPLICA_USER)],
        )
    )
    for namespace in (NAMESPACE, CREDENTIALS_NAMESPACE, ENVIRONMENT_NAMESPACE):
        await grant_replica(server, namespace)
    config = yaml.safe_load(await asyncio.to_thread(server.kubeconfig.read_text))
    for entry in config["users"]:
        entry["user"]["as"] = _REPLICA_USER
    one(config["clusters"])["cluster"]["server"] = via.url
    await asyncio.to_thread(path.write_text, yaml.safe_dump(config))
    return path


async def test_two_process_replicas_diverge_fail_closed_and_share_decisions(
    tmp_path: Path, history_db_url: str, postgres_admin_url: str, database_names: DatabaseNames
) -> None:
    ca = make_ca("test-replica-ca")
    cert, key = write_ca(ca, tmp_path, "replica")
    second_config_path = tmp_path / "second-replica-kubeconfig.yaml"
    async with (
        kubernetes_apiserver() as first_api,
        kubernetes_apiserver() as second_api,
        severable_proxy(second_api.kubeconfig) as second_path,
        egress_policy_controller(
            first_api,
            NAMESPACE,
            tmp_path / "first-policy-controller",
            workload_namespace=ENVIRONMENT_NAMESPACE,
            postgres_admin_url=postgres_admin_url,
            database_names=database_names,
        ) as first_policy,
        egress_policy_controller(
            second_api,
            NAMESPACE,
            tmp_path / "second-policy-controller",
            workload_namespace=ENVIRONMENT_NAMESPACE,
            postgres_admin_url=postgres_admin_url,
            database_names=database_names,
        ) as second_policy,
        recording_upstream(*issue_leaf(ca, UPSTREAM_HOST, tmp_path)) as upstream,
    ):
        # The replicas have independent live Environment objects and client SVIDs, under the same test root.
        seeded = [await seed(first_api, first_policy), await seed(second_api, second_policy)]
        server_directory = tmp_path / "replica-proxy-server"
        server_directory.mkdir()
        server_certificate = issue_workload_leaf(ca, EGRESS_PROXY_URI, server_directory, dns_name="localhost")
        client_contexts = []
        for index, environment in enumerate(seeded):
            directory = tmp_path / f"replica-client-{index}"
            directory.mkdir()
            certificate = issue_workload_leaf(ca, environment.runner.uri, directory)
            context = client_tls_context(ca)
            context.load_cert_chain(*(str(path) for path in certificate))
            client_contexts.append(context)
        first_tls, second_tls = client_contexts
        settings = [
            replica_settings(
                api_config=api_config, policy=policy, ca=(cert, key), svid_cert=server_certificate, svid_ca_file=cert
            )
            for api_config, policy in (
                (first_api.kubeconfig, first_policy.peer(EGRESS_PROXY_URI)),
                (
                    await revocable_kubeconfig(second_api, second_config_path, via=second_path),
                    second_policy.peer(EGRESS_PROXY_URI),
                ),
            )
        ]
        # Connections the client opened, by replica proxy port. A replica that sees a revocation while relaying a
        # request it admitted aborts the request by closing its connection, and aiohttp retries on a new one.
        opened: Counter[int] = Counter()

        async def count_connection(
            _session: aiohttp.ClientSession, trace: SimpleNamespace, _params: aiohttp.TraceConnectionCreateEndParams
        ) -> None:
            opened[trace.trace_request_ctx["port"]] += 1

        tracing = aiohttp.TraceConfig()
        tracing.on_connection_create_end.append(count_connection)
        async with (
            go_replica(settings[0], database_url=history_db_url, directory=tmp_path) as first,
            go_replica(settings[1], database_url=history_db_url, directory=tmp_path) as second,
            # Keep the same connection across watch recovery. aiohttp's default 15s idle
            # timeout can expire while health() waits on the separate gRPC connection.
            aiohttp.ClientSession(
                connector=aiohttp.TCPConnector(keepalive_timeout=120), trace_configs=[tracing]
            ) as client,
        ):

            async def get(
                replica: GoReplica,
                context: ssl.SSLContext,
                path: str,
                expected: int,
                *,
                denied_reason: str | None = None,
            ) -> None:
                async with client.get(
                    f"http://{UPSTREAM_HOST}:{upstream.http_port}/public/{path}",
                    proxy=f"https://localhost:{replica.proxy_listener.port}",
                    ssl=context,
                    trace_request_ctx={"port": replica.proxy_listener.port},
                ) as response:
                    await response.read()
                    assert response.status == expected, dict(response.headers)
                    if denied_reason is not None:
                        assert json.loads(response.headers["x-agentplane-egress"])["reason"] == denied_reason

            await get(first, first_tls, "first", 200)
            await get(second, second_tls, "second", 200)
            # Only one watch source observes revocation. No replica can acknowledge the other.
            await revoke_binding(first_policy)
            async for attempt in exception_attempts(timeout=10, interval=0.05):
                with attempt:
                    await get(first, first_tls, "revoked", 403)
            await get(second, second_tls, "still-current", 200)
            # Its API server now refuses the second replica's lists and watches of the Secrets namespace. RBAC
            # is checked only when a request starts, so cut the watches already open to make them restart.
            await k8s_client.RbacAuthorizationV1Api(second_api.api).delete_namespaced_role_binding(
                _REPLICA_USER, CREDENTIALS_NAMESPACE
            )
            second_path.sever()
            await second.process.health(serving=False)
            before = len(upstream.requests)
            unavailable_before = await asyncio.to_thread(
                _unavailable_decisions, history_db_url, host=UPSTREAM_HOST, method="GET"
            )
            # Its Secret watch is unavailable. Its PolicyService views stay current, so the refusal may
            # name the subject.
            async for attempt in exception_attempts(timeout=60, interval=0.5):
                with attempt:
                    await get(second, second_tls, "stale-existing-connection", 502, denied_reason="unavailable")
                    assert (
                        await asyncio.to_thread(
                            _unavailable_decisions, history_db_url, host=UPSTREAM_HOST, method="GET"
                        )
                    ) > unavailable_before
            assert len(upstream.requests) == before
            await revoke_binding(second_policy)
            await grant_replica(second_api, CREDENTIALS_NAMESPACE)
            # The Secret watch retries on client-go's backoff.
            async for attempt in AsyncRetrying(stop=stop_after_attempt(3), reraise=True):
                with attempt:
                    await second.process.health(serving=True)
            await get(second, second_tls, "recovered-revocation", 403)
            async for attempt in exception_attempts(timeout=10, interval=0.05):
                with attempt:
                    rows = await asyncio.to_thread(_decisions_of, history_db_url, SUBJECT_A)
                    producers = {producer for producer, _, _ in rows}
                    assert len(producers) == 2
                    # Every decision names the client connection it arrived on.
                    connections = [
                        {connection for row_producer, connection, _ in rows if row_producer == producer}
                        for producer in producers
                    ]
                    assert sorted(map(len, connections)) == sorted(opened.values())


async def test_go_proxy_finishes_an_admitted_request_after_sigterm(egress: Egress) -> None:
    """Termination takes the Pod out of rotation at once, yet lets the request already admitted finish."""
    upstream = egress.upstream
    async with aiohttp.ClientSession() as client:

        async def slow_status() -> int:
            async with client.get(
                f"http://{UPSTREAM_HOST}:{upstream.http_port}/public/slow", proxy=egress.svid_url, ssl=egress.client_tls
            ) as response:
                await response.read()
                return response.status

        pending = asyncio.create_task(slow_status())
        await asyncio.wait_for(upstream.slow_started.wait(), 10)
        egress.replica.process.terminate()
        await egress.replica.process.health(serving=False)
        # Readiness turns NOT_SERVING before the proxy listener finishes shutting down.
        async for attempt in exception_attempts(timeout=10, interval=0.05):
            with attempt:
                try:
                    _, writer = await asyncio.open_connection(egress.proxy_listener.host, egress.proxy_listener.port)
                except ConnectionRefusedError:
                    break
                writer.close()
                await writer.wait_closed()
                raise AssertionError("proxy listener still accepts connections while draining")
        assert not pending.done()
        upstream.slow_release.set()
        assert await asyncio.wait_for(pending, 10) == 200
    assert len(upstream.requests) == 1


async def test_header_substitution(egress: Egress) -> None:
    async with (
        aiohttp.ClientSession() as client,
        client.get(
            egress.url("/contract"),
            proxy=egress.svid_url,
            ssl=egress.client_tls,
            headers={"x-buildbuddy-api-key": placeholder_of(_CONTRACT_CREDENTIAL)},
        ) as response,
    ):
        assert response.status == 200
        await response.read()
    assert one(egress.upstream.requests)[2]["x-buildbuddy-api-key"] == "contract-secret"
    assert "proxy-authorization" not in one(egress.upstream.requests)[2]


async def test_real_binding_revocation_denies_the_next_connection(egress: Egress) -> None:
    async with aiohttp.ClientSession() as client:

        async def request_status() -> int:
            try:
                async with client.get(
                    egress.url("/contract"),
                    proxy=egress.svid_url,
                    ssl=egress.client_tls,
                    headers={"x-buildbuddy-api-key": placeholder_of(_CONTRACT_CREDENTIAL)},
                ) as response:
                    await response.read()
                    return response.status
            except aiohttp.ClientHttpProxyError as error:
                return error.status

        assert await request_status() == 200
        await revoke_binding(egress.policy)
        async for attempt in exception_attempts(timeout=10, interval=0.05):
            with attempt:
                assert await request_status() == 403
        before = len(egress.upstream.requests)
        assert await request_status() == 403
        assert len(egress.upstream.requests) == before


async def test_incremental_sse_and_websocket(egress: Egress) -> None:
    finish = asyncio.Event()

    async def sse(request: web.Request) -> web.StreamResponse:
        response = web.StreamResponse(headers={"Content-Type": "text/event-stream"})
        await response.prepare(request)
        await response.write(b"data: first\n\n")
        await finish.wait()
        await response.write_eof()
        return response

    async def websocket(request: web.Request) -> web.WebSocketResponse:
        response = web.WebSocketResponse()
        await response.prepare(request)
        async for message in response:
            assert message.type is aiohttp.WSMsgType.TEXT
            await response.send_str(f"upstream:{message.data}")
        return response

    app = web.Application()
    app.router.add_get("/contract-sse", sse)
    app.router.add_get("/contract-ws", websocket)
    runner = web.AppRunner(app)
    await runner.setup()
    site = web.TCPSite(
        runner,
        "127.0.0.1",
        0,
        ssl_context=server_tls_context(*issue_leaf(egress.upstream_ca, UPSTREAM_HOST, egress.tmp_path)),
    )
    await site.start()
    port = one(runner.addresses)[1]
    try:
        async with aiohttp.ClientSession() as client:
            async with client.get(
                f"https://{UPSTREAM_HOST}:{port}/contract-sse", proxy=egress.svid_url, ssl=egress.client_tls
            ) as response:
                assert response.status == 200
                async with asyncio.timeout(5):
                    assert await response.content.readline() == b"data: first\n"
                # The server is still waiting here: completion cannot explain the read.
                assert not finish.is_set()
                finish.set()
                await response.read()
            async with client.ws_connect(
                f"https://{UPSTREAM_HOST}:{port}/contract-ws", proxy=egress.svid_url, ssl=egress.client_tls
            ) as websocket_client:
                await websocket_client.send_str("first")
                async with asyncio.timeout(5):
                    assert (await websocket_client.receive()).data == "upstream:first"
                await websocket_client.send_str("second")
                async with asyncio.timeout(5):
                    assert (await websocket_client.receive()).data == "upstream:second"
    finally:
        finish.set()
        await runner.cleanup()


async def test_denial_has_zero_upstream_tcp_accepts(egress: Egress) -> None:
    accepted: list[asyncio.StreamWriter] = []
    observed = asyncio.Event()

    async def accept(_reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        accepted.append(writer)
        observed.set()
        writer.close()
        await writer.wait_closed()

    # Plain raw TCP sees accepts even if the proxy would fail its subsequent TLS
    # handshake. Counting aiohttp handlers would miss this security boundary.
    async with await asyncio.start_server(accept, "127.0.0.1", 0) as upstream:
        port = upstream.sockets[0].getsockname()[1]
        async with (
            aiohttp.ClientSession() as client,
            client.get(
                f"https://{UPSTREAM_HOST}:{port}/not-admitted", proxy=egress.svid_url, ssl=egress.client_tls
            ) as response,
        ):
            assert response.status == 403
            await response.read()
        assert accepted == []
        # Positive control proves the accept counter is attached to a live socket.
        _, writer = await asyncio.open_connection("127.0.0.1", port)
        async with asyncio.timeout(5):
            await observed.wait()
        writer.close()
        await writer.wait_closed()
        assert len(accepted) == 1


@pytest.mark.parametrize("tls", [True, False], ids=["tls-h2", "h2c"])
async def test_interactive_grpc_before_eof(egress: Egress, monkeypatch: pytest.MonkeyPatch, tls: bool) -> None:
    keypair = read_keypair(*issue_leaf(egress.upstream_ca, UPSTREAM_HOST, egress.tmp_path)) if tls else None
    finished = asyncio.Event()
    async with (
        recording_grpc_upstream(keypair, finished=finished) as (port, requests),
        sidecar_process(
            proxy=sidecar_proxy(
                f"localhost:{egress.proxy_listener.port}",
                ca_file=egress.runtime_ca_file,
                certificate=egress.client_certificate,
            )
        ) as sidecar,
    ):
        monkeypatch.setenv(
            "https_proxy" if tls else "grpc_proxy",
            f"http://{sidecar.proxy_listener.host}:{sidecar.proxy_listener.port}",
        )
        monkeypatch.setenv("no_proxy", "")
        channel = (
            grpc.aio.secure_channel(
                f"{UPSTREAM_HOST}:{port}",
                grpc.ssl_channel_credentials(root_certificates=egress.interception_ca.cert_pem),
            )
            if tls
            else grpc.aio.insecure_channel(f"{UPSTREAM_HOST}:{port}")
        )
        async with channel:
            call = channel.stream_stream(
                _CONTRACT_PATH, request_serializer=lambda value: value, response_deserializer=lambda value: value
            )(metadata=(("x-buildbuddy-api-key", placeholder_of(_CONTRACT_CREDENTIAL)),), timeout=10)
            for message in (b"first", b"second"):
                await call.write(message)
                assert await call.read() == b"upstream:" + message
            await call.done_writing()
            assert await call.read() is grpc.aio.EOF
            assert dict(await call.trailing_metadata() or ())["buildbuddy-test-trailer"] == "ok"
            assert finished.is_set()
            finished.clear()
            deadline = channel.stream_stream(
                _CONTRACT_PATH, request_serializer=lambda value: value, response_deserializer=lambda value: value
            )(metadata=(("x-buildbuddy-api-key", placeholder_of(_CONTRACT_CREDENTIAL)),), timeout=1)
            await deadline.write(b"before-deadline")
            assert await deadline.read() == b"upstream:before-deadline"
            with pytest.raises(grpc.aio.AioRpcError) as expired:
                await deadline.read()
            assert expired.value.code() is grpc.StatusCode.DEADLINE_EXCEEDED
            async with asyncio.timeout(5):
                await finished.wait()
            finished.clear()
            cancelled = channel.stream_stream(
                _CONTRACT_PATH, request_serializer=lambda value: value, response_deserializer=lambda value: value
            )(metadata=(("x-buildbuddy-api-key", placeholder_of(_CONTRACT_CREDENTIAL)),), timeout=10)
            await cancelled.write(b"before-cancel")
            assert await cancelled.read() == b"upstream:before-cancel"
            assert cancelled.cancel()
            with pytest.raises(asyncio.CancelledError):
                await cancelled.read()
            async with asyncio.timeout(5):
                await finished.wait()
    headers = dict(await requests.get())
    assert headers["x-buildbuddy-api-key"] == "contract-secret"
    assert "proxy-authorization" not in headers


if __name__ == "__main__":
    pytest_bazel.main()
