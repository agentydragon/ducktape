"""Serve a scripted Runtime directly to the Environments proxy over mTLS."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from pathlib import Path

import grpc
from cryptography import x509

from agentplane.env.runtime.control import environment_runtime_pb2
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import GATEWAY_RUNTIME_PROXY_URI, SANDBOX_CONTROLLER_URI
from agentplane.proto import environment_runtime_state_pb2

# gazelle:include_dep @pypi//protobuf

_WATCH_INTERVAL_S = 5


def _peer_uri(context: grpc.aio.ServicerContext) -> str | None:
    certificates = tuple(context.auth_context().get("x509_pem_cert", ()))
    if len(certificates) != 1:
        return None
    certificate = x509.load_pem_x509_certificate(certificates[0])
    try:
        names = certificate.extensions.get_extension_for_class(x509.SubjectAlternativeName).value
    except x509.ExtensionNotFound:
        return None
    uris = names.get_values_for_type(x509.UniformResourceIdentifier)
    return uris[0] if len(uris) == 1 else None


class _WatchStateInterceptor(grpc.aio.ServerInterceptor):
    def __init__(self, boot_id: str) -> None:
        self.boot_id = boot_id

    async def intercept_service(self, continuation, handler_call_details):
        if handler_call_details.method != "/agentplane.env.runtime.control.EnvironmentRuntime/WatchState":
            return await continuation(handler_call_details)

        async def watch_state(
            request: environment_runtime_pb2.WatchStateRequest, context: grpc.aio.ServicerContext
        ) -> AsyncIterator[environment_runtime_pb2.WatchStateResponse]:
            peer = _peer_uri(context)
            if peer != GATEWAY_RUNTIME_PROXY_URI and not (peer == SANDBOX_CONTROLLER_URI and request.observe_only):
                await context.abort(grpc.StatusCode.PERMISSION_DENIED, "unauthorized Runtime observer")
            if not request.environment_uid or not request.incarnation_uid:
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "Sandbox and incarnation are required")
            response = environment_runtime_pb2.WatchStateResponse(
                environment_uid=request.environment_uid,
                incarnation_uid=request.incarnation_uid,
                environment_runtime_boot_id=self.boot_id,
                facts=environment_runtime_state_pb2.EnvironmentRuntimeFacts(),
            )
            while True:
                yield response
                await asyncio.sleep(_WATCH_INTERVAL_S)

        return grpc.unary_stream_rpc_method_handler(
            watch_state,
            request_deserializer=environment_runtime_pb2.WatchStateRequest.FromString,
            response_serializer=environment_runtime_pb2.WatchStateResponse.SerializeToString,
        )


@asynccontextmanager
async def runner_server(
    listen_address: str, tls: config_pb2.TLS, add_services: Callable[[grpc.aio.Server], None], *, boot_id: str
) -> AsyncIterator[grpc.aio.Server]:
    """Serve the scripted Runner RPCs on `listen_address` until the context exits.

    `tls` carries the Runner's server certificate and the CA used to authenticate the Runtime proxy client.
    `add_services` registers the scripted Runner methods; WatchState is supplied by this fixture
    with the same `boot_id` that the scripted Runtime returns in GetStatus.
    """
    if not all(tls.HasField(field) for field in ("ca_file", "key_file", "cert_file")):
        raise ValueError("scripted Runner requires file-backed TLS credentials")
    root_certificates, private_key, certificate_chain = await asyncio.gather(
        asyncio.to_thread(Path(tls.ca_file).read_bytes),
        asyncio.to_thread(Path(tls.key_file).read_bytes),
        asyncio.to_thread(Path(tls.cert_file).read_bytes),
    )
    credentials = grpc.ssl_server_credentials(
        [(private_key, certificate_chain)], root_certificates=root_certificates, require_client_auth=True
    )
    server = grpc.aio.server(interceptors=(_WatchStateInterceptor(boot_id),))
    add_services(server)
    if server.add_secure_port(listen_address, credentials) == 0:
        raise OSError(f"could not bind scripted Runner to {listen_address}")
    await server.start()
    try:
        yield server
    finally:
        await server.stop(grace=0)
