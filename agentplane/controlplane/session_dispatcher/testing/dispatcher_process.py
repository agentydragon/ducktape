"""Run Sessions and its Environments peer against a supplied Kubernetes API and PostgreSQL."""

from __future__ import annotations

import asyncio
import subprocess
import tempfile
from collections.abc import AsyncIterator, Awaitable, Callable, Sequence
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
from google.protobuf import json_format
from google.protobuf.duration_pb2 import Duration
from python.runfiles import Runfiles

from agentplane.controlplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.controlplane.session_dispatcher import config_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.service_callers import service_caller_methods
from agentplane.identity.auth import delegation_pb2, listener_pb2
from agentplane.net.peertls import (
    config as runtime_transport,
    config_pb2 as peertls_config_pb2,  # collides with this module's config_pb2
)
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.postgres.background import testing as background_testing
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.testing.go_process import GoProcess, RestartGoProcess, WhileStopped, restartable_grpc_service
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, write_ca
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import Listener, listen_tcp

# gazelle:include_dep @pypi//protobuf


_DISPATCHER_FIXTURE = (
    "ducktape/agentplane/controlplane/session_dispatcher/testing/serving_fixture/dispatcher_fixture_/dispatcher_fixture"
)
_SESSION_DISPATCHER_URI = "spiffe://agentplane/session-dispatcher"


def _migrate(binary: Path, database_url: str, log_path: Path) -> None:
    try:
        result = subprocess.run(
            [binary, "--migrate-only"],
            env={"AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL": go_postgres_url(database_url)},
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
    except subprocess.TimeoutExpired as error:
        log_path.write_text(f"migration timed out\nstdout:\n{error.stdout!r}\nstderr:\n{error.stderr!r}")
        raise RuntimeError(f"Sessions migration timed out; see {log_path}") from error
    if result.returncode != 0:
        log_path.write_text(f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}")
        raise RuntimeError(f"Sessions migration failed with {result.returncode}; see {log_path}")


@dataclass
class DispatcherProcess:
    """Control plane process plus an independently restartable inventory peer."""

    _running: GoProcess
    target: str
    environment_service: EnvironmentServiceProcess
    policy_controller: PolicyController
    service_certificates: dict[str, tuple[Path, Path]]
    _restart: RestartGoProcess
    stop: Callable[[], Awaitable[None]]

    @property
    def process(self) -> asyncio.subprocess.Process:
        return self._running.process

    async def crash(self, *, while_stopped: WhileStopped | None = None) -> None:
        await self._running.kill()
        await self.restart(while_stopped=while_stopped)

    @property
    def client_tls(self) -> peertls_config_pb2.ClientTLS:
        cert_file, key_file = self.service_certificates[runtime_transport.APP_URI]
        return peertls_config_pb2.ClientTLS(
            ca_file=str(self.environment_service.ca_file),
            server_uri=_SESSION_DISPATCHER_URI,
            cert_file=str(cert_file),
            key_file=str(key_file),
            client_uri=runtime_transport.APP_URI,
        )

    def service_credentials(self, service: str) -> grpc.ChannelCredentials:
        return self.channel_credentials(client_certificate=self.service_certificates[service])

    def channel_credentials(self, *, client_certificate: tuple[Path, Path] | None = None) -> grpc.ChannelCredentials:
        """Verify the shared listener DNS SAN and optionally present a test workload SVID."""
        private_key = certificate_chain = None
        if client_certificate is not None:
            certificate_chain = client_certificate[0].read_bytes()
            private_key = client_certificate[1].read_bytes()
        return grpc.ssl_channel_credentials(
            root_certificates=self.environment_service.ca_file.read_bytes(),
            private_key=private_key,
            certificate_chain=certificate_chain,
        )

    def environment_runtime_client(
        self, service: str = runtime_transport.SESSIONS_URI, *, request_timeout_s: float = 20
    ) -> EnvironmentControlClient:
        """Call Runtime through this explicitly separate Environments listener."""
        return EnvironmentControlClient(
            control_target=self.environment_service.target,
            host_target=self.environment_service.runtime_target,
            request_timeout_s=request_timeout_s,
            channel_credentials=self.environment_service.channel_credentials(service),
        )

    async def restart(self, *, while_stopped: WhileStopped | None = None) -> None:
        """Replace the process while retaining its listener, database and deployment settings."""
        self._running = await self._restart(while_stopped)


@asynccontextmanager
async def run_dispatcher_with_environment(
    kubeconfig: Path,
    *,
    policy_controller: PolicyController,
    runtime_proxy_controller_callers: Sequence[str] = (),
    runtime_proxy_executor_callers: Sequence[str] = (),
    environment_runtime_ca: CertificateAuthority | None = None,
) -> AsyncIterator[DispatcherProcess]:
    """Run the control plane alongside an independent Runtime Gateway and its inventory peer.

    Both read Identities through `policy_controller`, whose namespace is the Environment namespace.
    """
    async with (
        run_environment_service(
            kubeconfig,
            policy_controller,
            caller_uri=runtime_transport.APP_URI,
            environment_runtime_ca=environment_runtime_ca,
            runtime_proxy_controller_callers=runtime_proxy_controller_callers,
            runtime_proxy_executor_callers=runtime_proxy_executor_callers,
        ) as environment_service,
        run_dispatcher(environment_service, policy_controller) as gateway,
    ):
        yield gateway


@asynccontextmanager
async def run_dispatcher(
    environment_service: EnvironmentServiceProcess,
    policy_controller: PolicyController,
    *,
    central_sampler: config_pb2.CentralSampler | None = None,
    rpc_listener: Listener | None = None,
    actions_delegation: delegation_pb2.ServiceDelegation | None = None,
) -> AsyncIterator[DispatcherProcess]:
    """Serve Sessions and Environments alongside a second inventory peer."""
    database_url = environment_service.database_url
    binary = Runfiles.CreateOrRaise().root() / _DISPATCHER_FIXTURE
    migration_log = undeclared_outputs_dir() / f"go-sessions-migration-{uuid4().hex}.log"
    await asyncio.to_thread(_migrate, binary, database_url, migration_log)

    # Keep client certificates available even when a test stops the Dispatcher early.
    with tempfile.TemporaryDirectory() as settings_dir:
        async with AsyncExitStack() as stack:
            if rpc_listener is None:
                rpc_listener = stack.enter_context(listen_tcp())
            settings_directory = Path(settings_dir)
            environment_runtime_ca_file, _ = write_ca(
                environment_service.ca, settings_directory, "environment-runtime-ca"
            )
            rpc_tls_directory = settings_directory / "rpc-tls"
            rpc_tls_directory.mkdir()
            rpc_cert, rpc_key = issue_workload_leaf(
                environment_service.ca, _SESSION_DISPATCHER_URI, rpc_tls_directory, dns_name="localhost"
            )
            rpc_settings = listener_pb2.Listener(
                listen_address=f"fd:{rpc_listener.socket.fileno()}",
                tls=listener_pb2.TLS(cert_file=str(rpc_cert), key_file=str(rpc_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(environment_runtime_ca_file)),
            )
            service_certificates = {}
            for service in (runtime_transport.APP_URI, runtime_transport.CENTRAL_SAMPLER_URI):
                directory = settings_directory / service.rsplit("/", 1)[-1]
                directory.mkdir()
                service_certificates[service] = issue_workload_leaf(environment_service.ca, service, directory)
            settings = config_pb2.Settings(
                database_pool=DatabasePool(max_open=8, max_idle=4),
                wake_budget=config_pb2.WakeBudget(
                    attempts_per_caller=10, window=Duration(seconds=60), deadline=Duration(seconds=600)
                ),
                background_migrations=background_testing.runner(),
                watch_lease=Duration(seconds=300),
                mailbox_notice_quiet=Duration(seconds=2),
                mailbox_notice_batchable_quiet=Duration(seconds=15),
                mailbox_notice_batchable_max_wait=Duration(seconds=30),
                mailbox_notice_max_wait=Duration(seconds=10),
                harness_host_request_timeout=Duration(seconds=10),
                watch_write_timeout=Duration(seconds=5),
                policy_namespace=policy_controller.namespace,
                identity_claims="disabled",
                route_grant_check="disabled",
                policy_service=policy_controller.peer(runtime_transport.SESSIONS_URI),
                rpc=rpc_settings,
                gateway_tls=environment_service.tls_for(
                    runtime_transport.SESSIONS_URI, server_uri=runtime_transport.RUNTIME_PROXY_URI
                ),
                gateway_target=environment_service.runtime_target,
                service_caller_methods=service_caller_methods(app=runtime_transport.APP_URI),
                central_sampler=central_sampler,
                dispatcher_service_delegation=actions_delegation,
            )
            settings_path = settings_directory / "settings.yaml"
            settings_path.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))
            environment = {
                **environment_service.fixture_env,
                "ENVIRONMENTS_TEST_SAMPLER_EXECUTOR": "1" if central_sampler is not None else "0",
                "AGENTPLANE_SESSIONS_CONFIG_FILE": str(settings_path),
                "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL": go_postgres_url(database_url),
            }
            credentials = grpc.ssl_channel_credentials(root_certificates=environment_runtime_ca_file.read_bytes())

            started, restart = await stack.enter_async_context(
                restartable_grpc_service(
                    binary, env=environment, listener=rpc_listener, credentials=credentials, log_name="go-sessions"
                )
            )
            yield DispatcherProcess(
                _running=started,
                target=f"localhost:{rpc_listener.port}",
                environment_service=environment_service,
                policy_controller=policy_controller,
                service_certificates=service_certificates,
                _restart=restart,
                stop=stack.aclose,
            )
