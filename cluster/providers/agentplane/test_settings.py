from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    POLICY_CONTROLLER_URI,
    ClientTLS,
    PolicyServicePeer,
)
from cluster.providers.agentplane.settings import Settings


def _peer(client_uri: str) -> PolicyServicePeer:
    return PolicyServicePeer(
        target="policy-controller.fake-namespace.svc:8083",
        tls=ClientTLS(
            ca_file=Path("/run/trust/ca.crt"),
            server_uri=POLICY_CONTROLLER_URI,
            cert_file=Path("/run/tls/tls.crt"),
            key_file=Path("/run/tls/tls.key"),
            client_uri=client_uri,
        ),
    )


def test_settings_accept_the_providers_own_service_identity() -> None:
    Settings(policy_service=_peer(CROSSPLANE_PROVIDER_AGENTPLANE_URI))


def test_settings_reject_another_service_identity() -> None:
    with pytest.raises(ValidationError):
        Settings(policy_service=_peer(ACTIONS_URI))


if __name__ == "__main__":
    pytest_bazel.main()
