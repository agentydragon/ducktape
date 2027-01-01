"""Run the production EnvironmentService and Runtime proxy listeners in a child process."""

# gazelle:include_dep @pypi//protobuf

import asyncio
import os
from collections.abc import AsyncIterator, Sequence
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Protocol

import asyncpg
import grpc
from google.protobuf.json_format import MessageToJson
from python.runfiles import Runfiles

from agentplane.controlplane.environments import config_pb2 as environments_config
from agentplane.controlplane.environments.api import environment_service_pb2_grpc as rpc
from agentplane.controlplane.environments.testing.environment_service_endpoint import (
    EnvironmentServiceEndpoint,
    environment_service_endpoint,
)
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.grpc.calls import ServiceError
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    CENTRAL_SAMPLER_URI,
    ENVIRONMENT_CONTROLLER_URI,
    POLICY_CONTROLLER_URI,
    RUNTIME_PROXY_URI,
    SESSIONS_URI,
)
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.proto import delegation_pb2
from agentplane.proto.identity_pb2 import EnvironmentDestination, Identity
from agentplane.testing.go_process import GoProcess, RestartGoProcess, WhileStopped, restartable_grpc_service
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf
from util.db_url import render_postgresql_url
from util.net import listen_tcp


class Runner(Protocol):
    @property
    def destination(self) -> EnvironmentDestination: ...


@dataclass
class RuntimeProxy:
    """The standalone Runtime proxy, restartable on the listener its callers keep dialing."""

    process: GoProcess
    _restart: RestartGoProcess

    async def restart(self, *, while_stopped: WhileStopped | None = None) -> None:
        """Stop it as a rollout would, run `while_stopped` with nothing serving, then start a replacement.

        The retained listener keeps accepting TCP connections in between, so callers time out rather than
        being refused.
        """
        self.process = await self._restart(while_stopped)

    async def crash(self, *, while_stopped: WhileStopped | None = None) -> None:
        """SIGKILL it without a graceful shutdown, then recover as `restart` does."""
        await self.process.kill()
        await self.restart(while_stopped=while_stopped)


@dataclass
class EnvironmentServiceProcess:
    """One production EnvironmentService peer and its Runtime proxy receiver."""

    target: str
    runtime_target: str
    client_uri: str
    # Another replica of the same deployment shares it.
    database_url: str
    fixture_env: dict[str, str]
    ca: CertificateAuthority
    ca_file: Path
    service_certificates: dict[str, tuple[Path, Path]]
    process: asyncio.subprocess.Process
    log_path: Path
    _restart: RestartGoProcess
    # Set once the proxy serves, unless `run_environment_service` ran without one.
    runtime_proxy: RuntimeProxy | None = None

    @property
    def tls(self) -> config_pb2.ClientTLS:
        """TLS for the primary caller supplied to `run_environment_service`."""
        return self.tls_for(self.client_uri)

    def tls_for(self, service: str, *, server_uri: str = ENVIRONMENT_CONTROLLER_URI) -> config_pb2.ClientTLS:
        cert_file, key_file = self.service_certificates[service]
        return config_pb2.ClientTLS(
            ca_file=str(self.ca_file),
            server_uri=server_uri,
            cert_file=str(cert_file),
            key_file=str(key_file),
            client_uri=service,
        )

    def channel_credentials(self, service: str) -> grpc.ChannelCredentials:
        cert_file, key_file = self.service_certificates[service]
        return grpc.ssl_channel_credentials(
            root_certificates=self.ca_file.read_bytes(),
            private_key=key_file.read_bytes(),
            certificate_chain=cert_file.read_bytes(),
        )

    def sampler_executor_credentials(self, identity_uid: str, session_id: str) -> grpc.ChannelCredentials:
        """Act for a Session on the Environments listener using the Sampler SVID."""
        data = delegation_pb2.Delegation(
            identity=Identity(uid=identity_uid), session=delegation_pb2.SessionProvenance(session_id=session_id)
        ).SerializeToString()

        class SessionDelegation(grpc.AuthMetadataPlugin):
            def __call__(self, context: grpc.AuthMetadataContext, callback: grpc.AuthMetadataPluginCallback) -> None:
                callback((("agentplane-delegation-bin", data),), None)

        return grpc.composite_channel_credentials(
            self.channel_credentials(CENTRAL_SAMPLER_URI), grpc.metadata_call_credentials(SessionDelegation())
        )

    def issue_workload_tls(self, uri: str, directory: Path) -> config_pb2.TLS:
        """Issue an Environment workload certificate trusted by this Environments peer."""
        directory.mkdir(parents=True, exist_ok=True)
        cert_file, key_file = issue_workload_leaf(self.ca, uri, directory)
        return config_pb2.TLS(cert_file=str(cert_file), key_file=str(key_file), ca_file=str(self.ca_file))

    async def restart(self, *, while_stopped: WhileStopped | None = None) -> None:
        """Replace the Environments process while retaining its listener, CA and credentials."""
        started = await self._restart(while_stopped)
        self.process = started.process
        self.log_path = started.stderr

    async def wait_for_runner(
        self, client: EnvironmentControlClient, environment: Runner, *, timeout_s: float = 15
    ) -> None:
        """Wait until `client` reaches the Environment Runtime through both proxies: HarnessHost through the Runtime
        Gateway and EnvironmentRuntime through this peer. Each opens its own Runtime watch, so one answering does
        not mean the other can. An attempt that outlives `client`'s per-call deadline is retried like UNAVAILABLE:
        `timeout_s` bounds the wait, and a stalled CI executor can hold a fresh connection past the per-call one."""
        destination = environment.destination
        runner = client.runner(destination)
        deadline = asyncio.get_running_loop().time() + timeout_s
        while True:
            if self.process.returncode is not None:
                raise RuntimeError(f"EnvironmentService exited with {self.process.returncode}; see {self.log_path}")
            try:
                await client.list_sessions(destination)
                await runner.status()
                return
            except ServiceError as error:
                if error.code not in (grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.ABORTED):
                    raise
                last_error: Exception = error
            except TimeoutError as error:
                last_error = error
            remaining = deadline - asyncio.get_running_loop().time()
            if remaining <= 0:
                raise TimeoutError(
                    f"Runtime proxy did not connect to Environment {destination.target.uid}"
                ) from last_error
            await asyncio.sleep(min(0.05, remaining))


@asynccontextmanager
async def run_environment_service(
    kubeconfig: Path,
    policy_controller: PolicyController,
    *,
    caller_uri: str,
    endpoint: EnvironmentServiceEndpoint | None = None,
    environment_runtime_ca: CertificateAuthority | None = None,
    environment_namespace: str | None = None,
    runtime_proxy: bool = True,
    reconcile: bool = False,
    assignment_timeout_s: int = 30,
    actions_delegation: bool = False,
    runtime_proxy_readers: Sequence[str] = (APP_URI, SESSIONS_URI),
    runtime_proxy_controller_callers: Sequence[str] = (),
    sampler_executor: bool = False,
) -> AsyncIterator[EnvironmentServiceProcess]:
    """Serve production methods and auth over a supplied Kubernetes API server.

    Identities are read through `policy_controller`. It serves the Environments of `environment_namespace`, by default the
    controller's namespace. Environments and templates are the records of the controller's Environments database, which
    every EnvironmentService of the test shares and the process migrates. It listens on `endpoint`, or on one of its
    own with `environment_runtime_ca` or a fresh CA.

    With `runtime_proxy`, the Runtime proxy uses its dedicated service SVID to connect to each Environment Runtime.
    Tests can enable Controller operations on the Gateway or Sampler Executor delegation on Environments.
    """
    if endpoint is not None and environment_runtime_ca is not None:
        raise ValueError("an endpoint brings its own CA")
    database_url = policy_controller.environments_database_url
    if database_url is None:
        raise ValueError("Policy Controller has no Environments database")
    # The Dispatcher shares the database and queries this schema by name.
    connection = await asyncpg.connect(render_postgresql_url(database_url, "postgresql"))
    try:
        await connection.execute("CREATE SCHEMA IF NOT EXISTS environment_records")
    finally:
        await connection.close()
    runfiles = Runfiles.Create()
    assert runfiles is not None
    binary = runfiles.Rlocation(
        "ducktape/agentplane/controlplane/environments/testing/serving_fixture/serving_fixture_/serving_fixture"
    )
    assert binary is not None
    async with AsyncExitStack() as stack:
        endpoint = endpoint or stack.enter_context(
            environment_service_endpoint(environment_runtime_ca or policy_controller.environment_ca)
        )
        listener, ca, ca_file = endpoint.listener, endpoint.ca, endpoint.ca_file
        directory = Path(stack.enter_context(TemporaryDirectory(prefix="environments-test-")))
        server_dir = directory / "server"
        server_dir.mkdir()
        cert, key = issue_workload_leaf(ca, ENVIRONMENT_CONTROLLER_URI, server_dir, dns_name="localhost")

        service_callers = (caller_uri,)
        # Grant the same inventory readers on every peer.
        service_readers = tuple(dict.fromkeys((*service_callers, SESSIONS_URI, POLICY_CONTROLLER_URI)))
        runtime_callers = tuple(
            dict.fromkeys(
                (
                    *service_callers,
                    *runtime_proxy_readers,
                    *runtime_proxy_controller_callers,
                    *((CENTRAL_SAMPLER_URI,) if sampler_executor else ()),
                    RUNTIME_PROXY_URI,
                    ENVIRONMENT_CONTROLLER_URI,
                )
            )
        )
        service_certificates: dict[str, tuple[Path, Path]] = {}
        for uri in runtime_callers:
            client_dir = directory / uri.rsplit("/", 1)[-1]
            client_dir.mkdir()
            service_certificates[uri] = issue_workload_leaf(ca, uri, client_dir, dns_name="localhost")

        runtime_proxy_cert, runtime_proxy_key = service_certificates[RUNTIME_PROXY_URI]
        policy_service = policy_controller.peer(ENVIRONMENT_CONTROLLER_URI)
        credentials = grpc.ssl_channel_credentials(root_certificates=ca.cert_pem)
        environment = {
            **os.environ,
            "KUBECONFIG": str(kubeconfig),
            "ENVIRONMENTS_TEST_RECONCILE": "1" if reconcile else "",
            "ENVIRONMENTS_TEST_NAMESPACE": environment_namespace or policy_controller.namespace,
            "ENVIRONMENTS_TEST_DATABASE_URL": go_postgres_url(database_url) + "&search_path=environment_records",
            "ENVIRONMENTS_TEST_POLICY_TARGET": policy_service.target,
            "ENVIRONMENTS_TEST_POLICY_CA": str(policy_service.tls.ca_file),
            "ENVIRONMENTS_TEST_POLICY_CERT": str(policy_service.tls.cert_file),
            "ENVIRONMENTS_TEST_POLICY_KEY": str(policy_service.tls.key_file),
            "ENVIRONMENTS_TEST_CALLERS": ",".join(service_callers),
            "ENVIRONMENTS_TEST_READERS": ",".join(service_readers),
            "ENVIRONMENTS_TEST_ACTIONS_DELEGATION": "1" if actions_delegation else "",
            "ENVIRONMENTS_TEST_SAMPLER_EXECUTOR": "1" if sampler_executor else "0",
            "ENVIRONMENTS_TEST_WAKE_EXECUTORS": SESSIONS_URI,
            "ENVIRONMENTS_TEST_LISTEN_ADDRESS": f"fd:{listener.socket.fileno()}",
            "ENVIRONMENTS_TEST_CERT": str(cert),
            "ENVIRONMENTS_TEST_KEY": str(key),
            "ENVIRONMENTS_TEST_CA": str(ca_file),
        }
        runtime_listener = stack.enter_context(listen_tcp())
        if runtime_proxy:
            environment["ENVIRONMENTS_TEST_LIFECYCLE_GATEWAY"] = f"localhost:{runtime_listener.port}"
            environment |= {
                "ENVIRONMENTS_TEST_RUNTIME_PROXY_CERT": str(runtime_proxy_cert),
                "ENVIRONMENTS_TEST_RUNTIME_PROXY_KEY": str(runtime_proxy_key),
                "ENVIRONMENTS_TEST_RUNTIME_PROXY_CA": str(ca_file),
                "ENVIRONMENTS_TEST_RUNTIME_READERS": ",".join(runtime_proxy_readers),
                "ENVIRONMENTS_TEST_RUNTIME_CONTROLLER_CALLERS": ",".join(runtime_proxy_controller_callers),
            }

        async with restartable_grpc_service(
            Path(binary), env=environment, listener=listener, credentials=credentials, log_name="environments"
        ) as (started, restart):
            peer = EnvironmentServiceProcess(
                runtime_target=f"localhost:{runtime_listener.port}",
                target=f"localhost:{listener.port}",
                client_uri=caller_uri,
                database_url=database_url,
                fixture_env=environment,
                ca=ca,
                ca_file=ca_file,
                service_certificates=service_certificates,
                process=started.process,
                log_path=started.stderr,
                _restart=restart,
            )

            if runtime_proxy:
                gateway = runfiles.Rlocation("ducktape/agentplane/runtime_gateway/cmd/runtime-gateway_/runtime-gateway")
                assert gateway is not None
                settings = environments_config.RuntimeGatewaySettings(
                    environments_target=peer.target,
                    environments_tls=peer.tls_for(RUNTIME_PROXY_URI),
                    metrics_bind_address="127.0.0.1:0",
                    health_probe_bind_address="127.0.0.1:0",
                )
                settings.rpc.listen_address = f"fd:{runtime_listener.socket.fileno()}"
                settings.rpc.tls.cert_file = str(runtime_proxy_cert)
                settings.rpc.tls.key_file = str(runtime_proxy_key)
                settings.rpc.spiffe.ca_file = str(ca_file)
                settings.runner_security.mtls.CopyFrom(
                    config_pb2.TLS(
                        cert_file=str(runtime_proxy_cert), key_file=str(runtime_proxy_key), ca_file=str(ca_file)
                    )
                )
                settings.max_reconnect_delay.FromMilliseconds(200)
                settings.assignment_timeout.FromSeconds(assignment_timeout_s)
                settings.runtime_heartbeat_timeout.FromSeconds(30)
                settings.environments_min_connect_timeout.FromSeconds(20)
                settings.http_read_header_timeout.FromSeconds(10)
                settings.shutdown_timeout.FromSeconds(5)
                path = directory / "runtime-gateway.json"
                path.write_text(MessageToJson(settings, preserving_proto_field_name=True))
                proxy, restart_proxy = await stack.enter_async_context(
                    restartable_grpc_service(
                        Path(gateway),
                        env={**os.environ, "AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE": str(path)},
                        listener=runtime_listener,
                        credentials=credentials,
                        log_name="runtime-gateway",
                    )
                )
                peer.runtime_proxy = RuntimeProxy(process=proxy, _restart=restart_proxy)
            yield peer


@asynccontextmanager
async def controller_service(
    kubeconfig: Path,
    policy: PolicyController,
    endpoint: EnvironmentServiceEndpoint,
    *,
    reconcile: bool,
    observe_runtime: bool = False,
    namespace: str | None = None,
) -> AsyncIterator[rpc.EnvironmentServiceStub]:
    async with (
        run_environment_service(
            kubeconfig,
            policy,
            caller_uri=ENVIRONMENT_CONTROLLER_URI,
            endpoint=endpoint,
            runtime_proxy=observe_runtime,
            reconcile=reconcile,
            environment_namespace=namespace,
        ) as peer,
        grpc.aio.secure_channel(peer.target, peer.channel_credentials(ENVIRONMENT_CONTROLLER_URI)) as channel,
    ):
        yield rpc.EnvironmentServiceStub(channel)
