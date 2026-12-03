"""Validate the central proxy's deployment settings."""

from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.egress.settings import Settings
from agentplane.identity.auth import listener
from agentplane.net.peertls.config import EGRESS_PROXY_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI


def _settings_data(**extra: object) -> dict[str, object]:
    return {
        "rules_namespace": "test-rules",
        "credentials_namespace": "test-credentials",
        "allowed_service_account_namespaces": frozenset({"test-sandboxes"}),
        "forward": listener.Listener(
            listen_address="127.0.0.1:8888",
            tls=listener.TLS(cert_file=Path("/svid/tls.crt"), key_file=Path("/svid/tls.key")),
            auth=[listener.SPIFFEAuth(ca_file=Path("/svid/ca.crt"))],
        ),
        "idle_timeout_seconds": 120,
        "read_header_timeout_seconds": 30,
        "ca_cert": Path("/ca.crt"),
        "ca_key": Path("/ca.key"),
        "log_levels": {},
        **extra,
    }


def _peer(client_uri: str) -> dict[str, object]:
    return {
        "target": "policy-controller.test:8443",
        "tls": {
            "ca_file": "/svid/ca.crt",
            "server_uri": POLICY_CONTROLLER_URI,
            "cert_file": "/svid/tls.crt",
            "key_file": "/svid/tls.key",
            "client_uri": client_uri,
        },
    }


def test_policy_service_is_required() -> None:
    with pytest.raises(ValidationError):
        Settings.model_validate(_settings_data())


def test_policy_service_accepts_the_proxy_as_caller() -> None:
    settings = Settings.model_validate(_settings_data(policy_service=_peer(EGRESS_PROXY_URI)))
    assert settings.model_dump(mode="json")["policy_service"]["tls"]["client_uri"] == EGRESS_PROXY_URI


def test_policy_service_rejects_another_caller() -> None:
    with pytest.raises(ValidationError):
        Settings.model_validate(_settings_data(policy_service=_peer(MCP_EDGE_URI)))


def test_inference_only_settings_do_not_require_egress_storage_or_ca() -> None:
    settings = Settings.model_validate({"egress_enabled": False})
    assert settings.egress_enabled is False
    assert settings.forward is None
    assert settings.policy_service is None


def test_egress_mode_still_requires_its_listener_and_policy_peer() -> None:
    with pytest.raises(ValidationError, match="rules_namespace is required"):
        Settings.model_validate({})


@pytest.mark.parametrize("field", ["idle_timeout_seconds", "read_header_timeout_seconds"])
def test_proxy_timeouts_are_required(field: str) -> None:
    data = _settings_data(policy_service=_peer(EGRESS_PROXY_URI))
    del data[field]
    with pytest.raises(ValidationError, match=field):
        Settings.model_validate(data)


@pytest.mark.parametrize("field", ["idle_timeout_seconds", "read_header_timeout_seconds"])
@pytest.mark.parametrize("value", [0, -1, 1.5, 9_223_372_037])
def test_proxy_timeouts_require_positive_whole_seconds(field: str, value: int | float) -> None:
    data = _settings_data(policy_service=_peer(EGRESS_PROXY_URI))
    data[field] = value
    with pytest.raises(ValidationError, match=field):
        Settings.model_validate(data)


def test_proxy_timeouts_serialize_to_the_go_settings_file() -> None:
    settings = Settings.model_validate(
        _settings_data(policy_service=_peer(EGRESS_PROXY_URI), idle_timeout_seconds=173, read_header_timeout_seconds=19)
    )
    data = settings.model_dump(mode="json")
    assert data["idle_timeout_seconds"] == 173
    assert data["read_header_timeout_seconds"] == 19


if __name__ == "__main__":
    pytest_bazel.main()
