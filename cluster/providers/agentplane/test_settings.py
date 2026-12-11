from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    PolicyServicePeer,
)
from cluster.providers.agentplane.settings import EnvironmentServicePeer, Settings


def _tls(server_uri: str, client_uri: str) -> ClientTLS:
    return ClientTLS(
        ca_file=Path("/run/trust/ca.crt"),
        server_uri=server_uri,
        cert_file=Path("/run/tls/tls.crt"),
        key_file=Path("/run/tls/tls.key"),
        client_uri=client_uri,
    )


def _peer(client_uri: str) -> PolicyServicePeer:
    return PolicyServicePeer(
        target="policy-controller.fake-namespace.svc:8083", tls=_tls(POLICY_CONTROLLER_URI, client_uri)
    )


def test_settings_accept_the_providers_own_service_identity() -> None:
    Settings(policy_service=_peer(CROSSPLANE_PROVIDER_AGENTPLANE_URI))


def test_settings_reject_another_service_identity() -> None:
    with pytest.raises(ValidationError):
        Settings(policy_service=_peer(ACTIONS_URI))


def test_environment_service_presents_the_provider_identity_to_the_sandbox_controller() -> None:
    target = "environments.fake-namespace.svc:8082"
    Settings(
        policy_service=_peer(CROSSPLANE_PROVIDER_AGENTPLANE_URI),
        environment_service=EnvironmentServicePeer(
            target=target, tls=_tls(SANDBOX_CONTROLLER_URI, CROSSPLANE_PROVIDER_AGENTPLANE_URI)
        ),
    )
    with pytest.raises(ValidationError):
        Settings(
            policy_service=_peer(CROSSPLANE_PROVIDER_AGENTPLANE_URI),
            environment_service=EnvironmentServicePeer(target=target, tls=_tls(SANDBOX_CONTROLLER_URI, ACTIONS_URI)),
        )
    with pytest.raises(ValidationError):
        EnvironmentServicePeer(target=target, tls=_tls(POLICY_CONTROLLER_URI, CROSSPLANE_PROVIDER_AGENTPLANE_URI))


if __name__ == "__main__":
    pytest_bazel.main()
