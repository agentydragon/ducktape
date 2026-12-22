"""Run the built Go History Service for consumer tests.

The service initializes its database before serving. A consumer reads it through the Python
`HistoryServiceClient` and writes it as a runner does, by pushing a journal to the ingress. The fixture
Policy Controller resolves the writers' workload registrations, while fixture readers and writers use
workload SVIDs.
"""

from __future__ import annotations

import asyncio
import subprocess
import tempfile
from collections.abc import AsyncIterator, Awaitable, Callable, Iterator, Sequence
from contextlib import aclosing, asynccontextmanager, contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from uuid import UUID, uuid4

import grpc
from google.protobuf import json_format
from google.protobuf.duration_pb2 import Duration
from kubernetes_asyncio import client as k8s_client
from python.runfiles import Runfiles
from tenacity import AsyncRetrying, retry_if_result, wait_fixed

from agentplane.grpc.calls import ServiceError
from agentplane.history_service import config_pb2
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.api.ingress import session_ingress_pb2, session_ingress_pb2_grpc
from agentplane.history_service.client import HistoryServiceClient
from agentplane.identity.auth import delegation_pb2, listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.policy.testing.policy_controller_process import PolicyController, PolicyControllers
from agentplane.policy.testing.workload_registrations import request_registration, revoke_registration
from agentplane.policy.v1 import policy_service_pb2
from agentplane.postgres.background import runner_pb2
from agentplane.proto import event_log_pb2, identity_pb2, session_pb2
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.go_process import GoProcess, RestartGoProcess, WhileStopped, restartable_grpc_service
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca, workload_uri, write_ca
from testing.postgres import PostgresDatabaseTemplate
from util.net import listen_tcp

# gazelle:include_dep @pypi//protobuf

_SERVICE = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/history_service/cmd/history-service_/history-service"
_DATABASE_URL_ENV = "AGENTPLANE_HISTORY_SERVICE_DATABASE_URL"
_CONFIG_FILE_ENV = "AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE"
# Bounds only a push or fold that stopped making progress.
_PROGRESS_BOUND_SECONDS = 30
# The ingress stores an announced snapshot only once history covers it, so a push meant to leave the feed state alone
# announces one beyond any history a test writes.
_UNCOVERED_CURSOR = 2**62

WRITER = ServiceAccountRef(namespace="test-sandbox-namespace", name="test-sandbox-runner")


# Tests run every background migration at once: their databases are small and have no replication slots.
_BACKGROUND_MIGRATIONS = runner_pb2.Runner(
    lease=Duration(seconds=60),
    lock_timeout=Duration(seconds=1),
    batch_delay=Duration(),
    pass_delay=Duration(),
    poll=Duration(seconds=1),
    max_retained_wal_bytes=1 << 30,
    status_interval=Duration(seconds=1),
)


def _listener(listen_address: str, *, cert_file: Path, key_file: Path, ca_file: Path) -> listener_pb2.Listener:
    return listener_pb2.Listener(
        listen_address=listen_address,
        tls=listener_pb2.TLS(cert_file=str(cert_file), key_file=str(key_file)),
        spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
    )


def migrate_history_database(database_url: str) -> None:
    """Bring a database to the History Service's schema with the serving binary's migration-only mode."""
    with tempfile.TemporaryDirectory() as temporary_directory:
        directory = Path(temporary_directory)
        ca = make_ca("history migration test")
        ca_file, _ = write_ca(ca, directory, "ca")
        cert_file, key_file = issue_workload_leaf(
            ca, "spiffe://agentplane/history-ingress", directory, dns_name="localhost"
        )
        settings = config_pb2.Settings(
            policy_service=peertls_config_pb2.PolicyServicePeer(
                target="test-policy-controller:8443",
                tls=peertls_config_pb2.ClientTLS(
                    ca_file=str(ca_file),
                    server_uri=POLICY_CONTROLLER_URI,
                    cert_file=str(cert_file),
                    key_file=str(key_file),
                    client_uri=HISTORY_SERVICE_URI,
                ),
            ),
            rpc=_listener("127.0.0.1:8080", cert_file=cert_file, key_file=key_file, ca_file=ca_file),
            ingress=config_pb2.Ingress(
                writer_namespaces=[WRITER.namespace],
                commit_entry_limit=128,
                commit_byte_limit=1 << 20,
                frame_queue_limit=16,
            ),
            background_migrations=_BACKGROUND_MIGRATIONS,
        )
        config = directory / "history-service.yaml"
        config.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))
        result = subprocess.run(
            [_SERVICE, "--migrate-only"],
            env={_DATABASE_URL_ENV: go_postgres_url(database_url), _CONFIG_FILE_ENV: str(config)},
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
    assert result.returncode == 0, result.stdout + result.stderr


@contextmanager
def migrated_history_template(admin_url: str, template_name: str) -> Iterator[PostgresDatabaseTemplate]:
    """A History database template the serving binary initialized once, for tests that clone many History databases."""
    with PostgresDatabaseTemplate(admin_url, template_name) as template:
        migrate_history_database(template.url)
        yield template


@dataclass(frozen=True)
class _WriterCredential:
    owner: policy_service_pb2.WorkloadRegistrationOwner
    cert_file: Path
    key_file: Path
    channel_credentials: grpc.ChannelCredentials


@dataclass
class GoHistoryService:
    database_url: str
    read_target: str
    ingress_target: str
    # Entered for the life of the service; `reader.new_client()` is an independent one.
    reader: HistoryServiceClient
    api: KubernetesApiServer
    process: GoProcess
    history_tls: peertls_config_pb2.ClientTLS
    reader_tls: peertls_config_pb2.ClientTLS
    svid_ca: CertificateAuthority
    directory: Path
    policy_controller: PolicyController
    # Each writer's Sandbox is registered through the Policy Controller of its namespace, whose EnvironmentService
    # serves it.
    policy_controllers: PolicyControllers
    _restart: RestartGoProcess
    default_writer: ServiceAccountRef = WRITER
    _writer_credentials: dict[tuple[ServiceAccountRef, str | None, str | None], _WriterCredential] = field(
        default_factory=dict, init=False
    )

    async def restart(self, *, while_stopped: WhileStopped | None = None) -> None:
        """Replace History while retaining its address, credentials and database."""
        self.process = await self._restart(while_stopped)

    async def writer_certificate(
        self, writer: ServiceAccountRef, *, identity_name: str, identity_uid: str
    ) -> tuple[Path, Path]:
        """The live workload SVID's certificate and key for another real client."""
        credential = await self._writer_credential(writer, identity_name=identity_name, identity_uid=identity_uid)
        return credential.cert_file, credential.key_file

    async def writer_channel_credentials(
        self, writer: ServiceAccountRef, *, identity_name: str | None = None, identity_uid: str | None = None
    ) -> grpc.ChannelCredentials:
        """A live Identity workload SVID the ingress resolves through the test API server."""
        credential = await self._writer_credential(writer, identity_name=identity_name, identity_uid=identity_uid)
        return credential.channel_credentials

    async def _writer_credential(
        self, writer: ServiceAccountRef, *, identity_name: str | None, identity_uid: str | None
    ) -> _WriterCredential:
        key = (writer, identity_name, identity_uid)
        if (existing := self._writer_credentials.get(key)) is not None:
            return existing

        writer_id = uuid4().hex
        owner, uri = await self._registered_writer(
            writer, writer_id, identity_name=identity_name, identity_uid=identity_uid
        )
        leaf_directory = self.directory / "history-writers" / writer_id
        leaf_directory.mkdir(parents=True, exist_ok=True)
        cert_file, key_file = issue_workload_leaf(self.svid_ca, uri, leaf_directory, dns_name="localhost")
        credential = _WriterCredential(
            owner=owner,
            cert_file=cert_file,
            key_file=key_file,
            channel_credentials=grpc.ssl_channel_credentials(
                root_certificates=self.svid_ca.cert_pem,
                private_key=key_file.read_bytes(),
                certificate_chain=cert_file.read_bytes(),
            ),
        )
        self._writer_credentials[key] = credential
        return credential

    async def _registered_writer(
        self, writer: ServiceAccountRef, writer_id: str, *, identity_name: str | None, identity_uid: str | None
    ) -> tuple[policy_service_pb2.WorkloadRegistrationOwner, str]:
        """The registration `writer`'s runner writes as, and its URI.

        A Sandbox named `writer` lends its runner's registration when it runs as the Identity asked for, and is
        registered for a runner Pod when it has none and names that Identity. Otherwise a Sandbox of the writer's own,
        running as the Identity, is registered for a runner Pod.
        """
        core = k8s_client.CoreV1Api(self.api.api)
        for namespace in {writer.namespace, self.policy_controller.namespace}:
            try:
                await core.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=namespace)))
            except k8s_client.ApiException as error:
                if error.status != 409:
                    raise
        records = self.policy_controllers.sandbox_records
        if (sandbox := await records.get(writer.namespace, writer.name)) is not None:
            owner = policy_service_pb2.WorkloadRegistrationOwner(
                namespace=writer.namespace, name=writer.name, environment_uid=sandbox["metadata"]["uid"]
            )
            async with self.policy_controller.client(SANDBOX_CONTROLLER_URI) as policy:
                current = await policy.inspect_workload_registration(owner)
            named = sandbox["spec"].get("identity", {}).get("name")
            if current is None and named is not None and identity_name in {None, named}:
                # A Sandbox no controller registered, as the app tests' runners are. PolicyService registers a
                # Sandbox only for the Identity it names.
                owner.subject.CopyFrom(await self._writer_identity(writer, named, identity_uid))
                return owner, await self._register(owner, pod_name=writer.name)
            if current is not None and identity_name in {None, current.subject.name}:
                if identity_uid not in {None, current.subject.uid}:
                    raise ValueError(f"Sandbox {writer} runs as another incarnation of Identity {identity_name!r}")
                owner.subject.CopyFrom(current.subject)
                return owner, workload_uri(writer.namespace, writer.name, current.credential_id)

        identity = await self._writer_identity(writer, identity_name or f"history-{writer_id}", identity_uid)
        name = f"history-{writer_id}"
        sandbox = await records.create(
            writer.namespace,
            name,
            {"template": "test-template", "running": True, "identity": {"name": identity.name}},
            identity_uid=identity.uid,
        )
        owner = policy_service_pb2.WorkloadRegistrationOwner(
            namespace=writer.namespace, name=name, environment_uid=sandbox["metadata"]["uid"], subject=identity
        )
        return owner, await self._register(owner, pod_name=name)

    async def _writer_identity(
        self, writer: ServiceAccountRef, identity_name: str, identity_uid: str | None
    ) -> identity_pb2.Identity:
        """`identity_name`, created unless `identity_uid` names the incarnation that must already exist."""
        if identity_uid is None:
            identity = await self.policy_controller.ensure_identity(
                identity_name, f"History test writer {writer.namespace}/{writer.name}"
            )
        else:
            existing = await self.policy_controller.get_identity(identity_name)
            if existing is None:
                raise ValueError(f"History writer Identity {identity_name!r} does not exist")
            identity = existing
        if identity_uid is not None and identity.identity.uid != identity_uid:
            raise ValueError(f"History writer Identity {identity_name!r} is not the attached incarnation")
        return identity_pb2.Identity(name=identity_name, uid=identity.identity.uid)

    async def _register(self, owner: policy_service_pb2.WorkloadRegistrationOwner, *, pod_name: str) -> str:
        """Register `owner` for a runner Pod as the Sandbox Controller does, returning its URI."""
        controller = await self.policy_controllers.serving(owner.namespace, workload_registrations=True)
        unbound = await request_registration(
            controller, self.api, policy_service_pb2.EnsureWorkloadRegistrationRequest(owner=owner)
        )
        bound = await request_registration(
            controller,
            self.api,
            policy_service_pb2.EnsureWorkloadRegistrationRequest(
                owner=owner, pod_uid=str(uuid4()), pod_name=pod_name, expected_credential_id=unbound.credential_id
            ),
        )
        return bound.uri

    async def revoke_writer(self, writer: ServiceAccountRef, *, identity_name: str, identity_uid: str) -> None:
        """Remove the workload registration before deleting its Identity."""
        key = (writer, identity_name, identity_uid)
        await revoke_registration(self.policy_controller, self._writer_credentials[key].owner)
        del self._writer_credentials[key]

    async def push(
        self,
        session_id: UUID,
        entries: Sequence[event_log_pb2.EventEntry],
        *,
        writer: ServiceAccountRef | None = None,
        attached: session_pb2.Attached | None = None,
    ) -> int:
        """Push `entries` of the Session's journal as `writer`'s runner does, returning the cursor committed through.

        `attached` is the runner's snapshot, announced first; without one the push stores no snapshot and leaves the
        Session's feed state as it was. Without `entries` the call only binds the Session to `writer` and announces
        `attached`.
        """
        announce = session_pb2.Attached(last_cursor=_UNCOVERED_CURSOR)
        if attached is not None:
            announce.CopyFrom(attached)
        announce.session_id = str(session_id)
        writer_credentials = await self.writer_channel_credentials(
            writer or self.default_writer,
            identity_name=announce.execution_identity.name or None if announce.HasField("execution_identity") else None,
            identity_uid=announce.execution_identity.uid or None if announce.HasField("execution_identity") else None,
        )
        async with (
            asyncio.timeout(_PROGRESS_BOUND_SECONDS),
            grpc.aio.secure_channel(self.ingress_target, writer_credentials) as channel,
        ):
            call = session_ingress_pb2_grpc.SessionJournalIngressStub(channel).Push()

            async def acknowledged_cursor() -> int:
                acknowledgement = await call.read()
                assert isinstance(acknowledgement, session_ingress_pb2.Acknowledgement), (
                    "the ingress closed the call before acknowledging"
                )
                return acknowledgement.cursor

            await call.write(session_ingress_pb2.PushRequest(announce=announce))
            for entry in entries:
                await call.write(session_ingress_pb2.PushRequest(entry=entry))
            # Closing the call commits what arrived without acknowledging it, so wait for the acknowledgement first.
            committed = await acknowledged_cursor()
            while committed < max((entry.cursor for entry in entries), default=0):
                committed = await acknowledged_cursor()
            await call.done_writing()
            assert await call.code() == grpc.StatusCode.OK, await call.details()
            return committed

    async def until(self, holds: Callable[[], Awaitable[bool]]) -> None:
        """Return once `holds()` is true, asking at the watch's opening and after every change the fold notices."""
        async with asyncio.timeout(_PROGRESS_BOUND_SECONDS), aclosing(self.reader.watch_session_summaries()) as changes:
            async for _ in changes:
                if await holds():
                    return
        raise AssertionError("the summaries watch ended before the condition held")

    async def settled(
        self, session_id: UUID, condition: Callable[[history_service_pb2.SessionSummary], bool]
    ) -> history_service_pb2.SessionSummary:
        """The Session's summary once `condition` holds of it."""
        latest: history_service_pb2.SessionSummary | None = None

        async def holds() -> bool:
            nonlocal latest
            try:
                latest = await self.reader.get_session_summary(str(session_id))
            except ServiceError as error:
                if error.code != grpc.StatusCode.NOT_FOUND:
                    raise
                return False
            return condition(latest)

        try:
            await self.until(holds)
        except TimeoutError as error:
            error.add_note(f"the last summary of {session_id}:\n{latest}")
            raise
        assert latest is not None
        return latest

    async def folded(self, session_id: UUID, through: int) -> history_service_pb2.SessionSummary:
        """The Session's summary once the fold has reached `through`."""
        return await self.settled(session_id, lambda summary: summary.folded_through >= through)


async def wait_for_history_session(history: HistoryServiceClient, session_id: str) -> None:
    """Wait until History records the Session."""
    while True:
        async with aclosing(history.watch_recorded_sessions(after_position=0)) as recorded_sessions:
            async for recorded in recorded_sessions:
                if str(recorded.session_id) == session_id:
                    return


async def wait_for_history_snapshot(
    history: HistoryServiceClient, session_id: str, *, timeout_s: float
) -> session_pb2.Attached:
    """Wait for a recorded Session's raw feed to contain its announced snapshot."""

    async def announced() -> session_pb2.Attached | None:
        page = await history.read_session_events(session_id, after_cursor=0, limit=1)
        if not page.HasField("feed_state") or not page.feed_state.HasField("attached"):
            return None
        attached = session_pb2.Attached()
        attached.CopyFrom(page.feed_state.attached)
        attached.last_cursor = page.last_cursor
        return attached

    async with asyncio.timeout(timeout_s):
        snapshot: session_pb2.Attached | None = await AsyncRetrying(
            retry=retry_if_result(lambda result: result is None), wait=wait_fixed(0.05)
        )(announced)
    assert snapshot is not None
    return snapshot


@asynccontextmanager
async def go_history_service(
    database_url: str,
    *,
    api: KubernetesApiServer,
    policy_controller: PolicyController,
    policy_controllers: PolicyControllers,
    directory: Path,
    writer_namespaces: Sequence[str] = (WRITER.namespace,),
    default_writer: ServiceAccountRef = WRITER,
    sampler_service_actor: str | None = None,
    actions_delegation: delegation_pb2.ServiceDelegation | None = None,
    svid_ca: CertificateAuthority | None = None,
) -> AsyncIterator[GoHistoryService]:
    """The Go History Service on `database_url`, using service SVID reads and workload SVID writes.

    It resolves Identities through `policy_controller`, one of `policy_controllers`, which register writers' Sandboxes.
    """
    with listen_tcp() as reader_listener:
        svid_ca = svid_ca or make_ca("history test services")
        policy_service = policy_controller.peer(HISTORY_SERVICE_URI)
        config = directory / "history-service.yaml"
        reader_fd = reader_listener.socket.fileno()
        tls_directory = directory / "history-tls"
        tls_directory.mkdir()
        ca_file, _ = write_ca(svid_ca, tls_directory, "ca")
        server_directory = tls_directory / "server"
        server_directory.mkdir()
        server_cert, server_key = issue_workload_leaf(
            svid_ca, HISTORY_SERVICE_URI, server_directory, dns_name="localhost"
        )
        reader_directory = tls_directory / "reader"
        reader_directory.mkdir()
        reader_cert, reader_key = issue_workload_leaf(svid_ca, APP_URI, reader_directory, dns_name="localhost")
        reader_channel_credentials = grpc.ssl_channel_credentials(
            root_certificates=svid_ca.cert_pem,
            private_key=reader_key.read_bytes(),
            certificate_chain=reader_cert.read_bytes(),
        )
        sampler_directory = tls_directory / "central-sampler"
        sampler_directory.mkdir()
        sampler_cert, sampler_key = issue_workload_leaf(
            svid_ca, CENTRAL_SAMPLER_URI, sampler_directory, dns_name="localhost"
        )
        history_tls = peertls_config_pb2.ClientTLS(
            ca_file=str(ca_file),
            server_uri=HISTORY_SERVICE_URI,
            cert_file=str(sampler_cert),
            key_file=str(sampler_key),
            client_uri=CENTRAL_SAMPLER_URI,
        )
        settings = config_pb2.Settings(
            reader_service_callers=[APP_URI, CENTRAL_SAMPLER_URI],
            service_delegation=actions_delegation,
            policy_service=policy_service,
            request_timeout=Duration(seconds=10),
            rpc=_listener(f"fd:{reader_fd}", cert_file=server_cert, key_file=server_key, ca_file=ca_file),
            ingress=config_pb2.Ingress(
                writer_namespaces=writer_namespaces,
                sampler_service_actor=sampler_service_actor,
                # Tests compare the archive with the runner's journal entry by entry.
                settle_deltas=False,
                commit_entry_limit=128,
                commit_byte_limit=1 << 20,
                frame_queue_limit=16,
            ),
            # The fold also runs when a commit announces itself; the interval only bounds a missed notice.
            fold_interval=Duration(nanos=50_000_000),
            background_migrations=_BACKGROUND_MIGRATIONS,
        )
        config.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))

        async with restartable_grpc_service(
            _SERVICE,
            env={_DATABASE_URL_ENV: go_postgres_url(database_url), _CONFIG_FILE_ENV: str(config)},
            listener=reader_listener,
            credentials=reader_channel_credentials,
            log_name="history-service",
        ) as (process, restart):
            read_target = f"localhost:{reader_listener.port}"
            service = GoHistoryService(
                database_url=database_url,
                read_target=read_target,
                ingress_target=read_target,
                reader=HistoryServiceClient(
                    read_target, request_timeout_s=20, channel_credentials=reader_channel_credentials
                ),
                api=api,
                process=process,
                _restart=restart,
                history_tls=history_tls,
                reader_tls=peertls_config_pb2.ClientTLS(
                    ca_file=str(ca_file),
                    server_uri=HISTORY_SERVICE_URI,
                    cert_file=str(reader_cert),
                    key_file=str(reader_key),
                    client_uri=APP_URI,
                ),
                svid_ca=svid_ca,
                directory=directory,
                policy_controller=policy_controller,
                policy_controllers=policy_controllers,
                default_writer=default_writer,
            )
            async with service.reader:
                yield service
