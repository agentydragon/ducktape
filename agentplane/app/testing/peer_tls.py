"""Workload-CA mutual TLS between the app's App SVID and one fake peer service."""

from dataclasses import dataclass
from pathlib import Path

import grpc

from agentplane.net.peertls import config_pb2 as peertls_config_pb2
from agentplane.net.peertls.config import APP_URI
from agentplane.testing.tls import issue_workload_leaf, make_ca

# gazelle:include_dep @pypi//protobuf


@dataclass(frozen=True)
class AppPeerTLS:
    # The fake peer's server SVID; it requires a client certificate from the same CA.
    server_credentials: grpc.ServerCredentials
    # The app's settings for calling the peer with the App SVID.
    client: peertls_config_pb2.ClientTLS


def app_peer_tls(directory: Path, server_uri: str) -> AppPeerTLS:
    """A fresh CA issuing `server_uri` to the peer and the App SVID to the app, under `directory`."""
    ca = make_ca(f"{server_uri} test trust")
    server_directory, client_directory = directory / "server", directory / "app"
    server_directory.mkdir(parents=True)
    client_directory.mkdir()
    ca_file = directory / "ca.pem"
    ca_file.write_bytes(ca.cert_pem)
    server_cert, server_key = issue_workload_leaf(ca, server_uri, server_directory)
    client_cert, client_key = issue_workload_leaf(ca, APP_URI, client_directory)
    return AppPeerTLS(
        server_credentials=grpc.ssl_server_credentials(
            [(server_key.read_bytes(), server_cert.read_bytes())],
            root_certificates=ca.cert_pem,
            require_client_auth=True,
        ),
        client=peertls_config_pb2.ClientTLS(
            ca_file=str(ca_file),
            server_uri=server_uri,
            cert_file=str(client_cert),
            key_file=str(client_key),
            client_uri=APP_URI,
        ),
    )
