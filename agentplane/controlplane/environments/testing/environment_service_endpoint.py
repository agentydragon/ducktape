"""Where an EnvironmentService listens, bound before it starts."""

from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from tempfile import TemporaryDirectory

from google.protobuf import duration_pb2

from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ENVIRONMENT_CONTROLLER_URI, POLICY_CONTROLLER_URI
from agentplane.policy import config_pb2
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca, write_ca
from util.net import Listener, listen_tcp

# The generated stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

_REQUEST_TIMEOUT = duration_pb2.Duration(seconds=10)


@dataclass(frozen=True)
class EnvironmentServiceEndpoint:
    """Where an EnvironmentService listens and the CA its peers trust, bound before it starts, so that a Policy
    Controller it reads Identities from can name it."""

    listener: Listener
    ca: CertificateAuthority
    ca_file: Path
    directory: Path

    @property
    def target(self) -> str:
        return f"localhost:{self.listener.port}"

    def policy_controller_peer(self) -> config_pb2.EnvironmentServicePeer:
        """EnvironmentService as a Policy Controller reads it for its Environment checks, with an SVID this CA issued."""
        client_dir = self.directory / "policy-controller"
        client_dir.mkdir(exist_ok=True)
        cert_file, key_file = issue_workload_leaf(self.ca, POLICY_CONTROLLER_URI, client_dir)
        return config_pb2.EnvironmentServicePeer(
            target=self.target,
            request_timeout=_REQUEST_TIMEOUT,
            tls=peertls_config_pb2.ClientTLS(
                ca_file=str(self.ca_file),
                server_uri=ENVIRONMENT_CONTROLLER_URI,
                cert_file=str(cert_file),
                key_file=str(key_file),
                client_uri=POLICY_CONTROLLER_URI,
            ),
        )


@contextmanager
def environment_service_endpoint(ca: CertificateAuthority | None = None) -> Iterator[EnvironmentServiceEndpoint]:
    """Bind an EnvironmentService listener, with `ca` or a fresh CA, for the context's life."""
    with TemporaryDirectory(prefix="environments-test-") as work, listen_tcp() as listener:
        directory = Path(work)
        ca = ca or make_ca("EnvironmentService fixture")
        ca_file, _ = write_ca(ca, directory, "ca")
        yield EnvironmentServiceEndpoint(listener=listener, ca=ca, ca_file=ca_file, directory=directory)
