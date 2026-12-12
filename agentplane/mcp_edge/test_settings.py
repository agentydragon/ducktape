"""The Python deployment contract holds MCP Identity policy and listener settings."""

from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.mcp_edge.settings import Settings
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI


def _policy_service(**overrides: object) -> dict[str, object]:
    return {
        "target": "policy-controller:8443",
        "tls": {
            "ca_file": Path("/etc/agentplane/ca/ca.crt"),
            "server_uri": POLICY_CONTROLLER_URI,
            "cert_file": Path("/var/run/secrets/agentplane-mcp/tls.crt"),
            "key_file": Path("/var/run/secrets/agentplane-mcp/tls.key"),
            "client_uri": MCP_EDGE_URI,
        },
        **overrides,
    }


def _settings_source() -> dict[str, object]:
    return {
        "actions_target": "actions:8080",
        "docs_url": "http://docs:8080",
        "docs_timeout_seconds": 10,
        "policy_service": _policy_service(),
        "rpc_tls": {
            "listen": "0.0.0.0:8443",
            "cert_file": Path("/etc/agentplane/tls/tls.crt"),
            "key_file": Path("/etc/agentplane/tls/tls.key"),
        },
        "operator_oidc": {
            "issuer": "https://operator.example",
            "audience": "test-edge",
            "jwks_uri": "https://operator.example/jwks",
        },
        "identity_claims": {"mode": "off", "call_timeout_seconds": 5, "sync_period_seconds": 60},
    }


def _oauth_settings() -> dict[str, object]:
    return {
        "upstream_client_id": "client",
        "upstream_client_secret_file": Path("/etc/agentplane-mcp/client-secret"),
        "base_url": "https://edge.example",
        "integration_app_url": "https://app.example",
        "upstream_issuer": "https://operator.example/issuer",
        "upstream_subject": "subject",
        "approving_operator": {"issuer": "https://operator.example", "subject": "operator"},
    }


def test_identity_settings_are_typed() -> None:
    source = _settings_source()
    settings = Settings.model_validate(source)
    assert settings.actions_token_file is None
    assert "operator_services" not in settings.model_dump(mode="json")

    source["actions_token_file"] = "/var/run/actions"
    settings = Settings.model_validate(source)
    assert settings.actions_token_file == "/var/run/actions"


def test_identity_claims_are_required_and_bounded() -> None:
    source = _settings_source()
    del source["identity_claims"]
    with pytest.raises(ValidationError):
        Settings.model_validate(source)
    for claims in (
        {"mode": "maybe", "call_timeout_seconds": 5, "sync_period_seconds": 60},
        {"mode": "on", "call_timeout_seconds": 0, "sync_period_seconds": 60},
        {"mode": "on", "call_timeout_seconds": 5},
    ):
        with pytest.raises(ValidationError):
            Settings.model_validate({**_settings_source(), "identity_claims": claims})


def test_tls_grpc_listener_is_required_and_plaintext_port_is_unknown() -> None:
    source = _settings_source()
    del source["rpc_tls"]
    with pytest.raises(ValidationError):
        Settings.model_validate(source)
    with pytest.raises(ValidationError):
        Settings.model_validate({**_settings_source(), "port": 8080})


def test_operator_services_require_the_additional_mutual_tls_listener() -> None:
    rpc_tls = {
        "listen": "0.0.0.0:8082",
        "cert_file": Path("/etc/agentplane/tls/tls.crt"),
        "key_file": Path("/etc/agentplane/tls/tls.key"),
        "client_ca_file": Path("/etc/agentplane/tls/client-ca.crt"),
    }
    settings = Settings.model_validate(
        {**_settings_source(), "rpc_tls": rpc_tls, "operator_services": ["spiffe://agentplane/app"]}
    )
    assert settings.rpc_tls is not None
    assert settings.operator_services == ["spiffe://agentplane/app"]

    for values in (
        {"operator_services": ["spiffe://agentplane/app"]},
        {
            "rpc_tls": {key: value for key, value in rpc_tls.items() if key != "client_ca_file"},
            "operator_services": ["spiffe://agentplane/app"],
        },
        {"rpc_tls": rpc_tls},
        {"rpc_tls": rpc_tls, "operator_services": ["spiffe://agentplane/not-a-service"]},
        {"rpc_tls": rpc_tls, "operator_services": ["spiffe://agentplane/app", "spiffe://agentplane/app"]},
    ):
        with pytest.raises(ValidationError):
            Settings.model_validate({**_settings_source(), **values})


def test_oauth_accepts_either_the_projected_token_or_exact_edge_svid() -> None:
    token = Settings.model_validate(
        {**_settings_source(), "actions_token_file": "/var/run/actions", "oauth": _oauth_settings()}
    )
    assert token.actions_token_file == "/var/run/actions"

    tls = {"ca_file": Path("/etc/agentplane/ca/ca.crt"), "server_uri": "spiffe://agentplane/actions"}
    server_tls = Settings.model_validate(
        {**_settings_source(), "actions_tls": tls, "actions_token_file": "/var/run/actions", "oauth": _oauth_settings()}
    )
    assert server_tls.actions_tls is not None
    assert not server_tls.actions_tls.uses_svid

    svid = Settings.model_validate(
        {
            **_settings_source(),
            "actions_tls": {
                **tls,
                "cert_file": Path("/var/run/secrets/agentplane-mcp/tls.crt"),
                "key_file": Path("/var/run/secrets/agentplane-mcp/tls.key"),
                "client_uri": "spiffe://agentplane/mcp-edge",
            },
            "oauth": _oauth_settings(),
        }
    )
    assert svid.actions_tls is not None
    assert svid.actions_tls.uses_svid
    assert svid.actions_token_file is None


def test_oauth_rejects_missing_mixed_or_wrong_action_caller_credentials() -> None:
    server_tls = {"ca_file": Path("/etc/agentplane/ca/ca.crt"), "server_uri": "spiffe://agentplane/actions"}
    tls = {
        "ca_file": Path("/etc/agentplane/ca/ca.crt"),
        "server_uri": "spiffe://agentplane/actions",
        "cert_file": Path("/var/run/secrets/agentplane-mcp/tls.crt"),
        "key_file": Path("/var/run/secrets/agentplane-mcp/tls.key"),
        "client_uri": "spiffe://agentplane/mcp-edge",
    }
    invalid = (
        {**_settings_source(), "oauth": _oauth_settings()},
        {**_settings_source(), "actions_tls": server_tls, "oauth": _oauth_settings()},
        {
            **_settings_source(),
            "actions_tls": tls,
            "actions_token_file": "/var/run/actions",
            "oauth": _oauth_settings(),
        },
        {
            **_settings_source(),
            "actions_tls": {**tls, "client_uri": "spiffe://agentplane/app"},
            "oauth": _oauth_settings(),
        },
    )
    for source in invalid:
        with pytest.raises(ValidationError):
            Settings.model_validate(source)


def test_oauth_file_also_requires_an_action_caller_credential() -> None:
    with pytest.raises(ValidationError):
        Settings.model_validate({**_settings_source(), "oauth_file": Path("/etc/agentplane-mcp/oauth.yaml")})


def test_policy_service_is_an_exact_mutual_tls_caller_as_the_edge() -> None:
    source = _settings_source()
    del source["policy_service"]
    with pytest.raises(ValidationError):
        Settings.model_validate(source)
    tls = _policy_service()["tls"]
    assert isinstance(tls, dict)
    for invalid in (
        _policy_service(target=""),
        _policy_service(tls={**tls, "client_uri": APP_URI}),
        _policy_service(tls={**tls, "server_uri": ACTIONS_URI}),
        _policy_service(tls={"ca_file": tls["ca_file"], "server_uri": POLICY_CONTROLLER_URI}),
    ):
        with pytest.raises(ValidationError):
            Settings.model_validate({**_settings_source(), "policy_service": invalid})


if __name__ == "__main__":
    pytest_bazel.main()
