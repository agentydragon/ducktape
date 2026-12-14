"""The sidecar authoring model keeps invalid hop settings out of rendered settings."""

import json
from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.egress.sidecar_config import (
    POSTGRES_LISTEN_ADDRESS,
    Proxy,
    Settings,
    SpiffeProxyAuth,
    TLSProxyTransport,
    WorkloadRoute,
)


@pytest.mark.parametrize(
    "transport",
    [
        {"mode": "plaintext", "ca_file": "/ca", "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k"}},
        {"mode": "tls", "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k"}},
        {"mode": "tls", "ca_file": "relative", "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k"}},
        {"mode": "tls", "ca_file": "/ca", "auth": {"mode": "spiffe", "cert_file": "relative", "key_file": "/k"}},
        {"mode": "tls", "ca_file": "/ca", "auth": {"mode": "spiffe", "cert_file": "/c"}},
        {"mode": "tls", "ca_file": "/ca", "auth": {"mode": "token", "cert_file": "/c", "key_file": "/k"}},
        {
            "mode": "tls",
            "ca_file": "/ca",
            "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k", "token_file": "/token"},
        },
    ],
)
def test_rejects_invalid_proxy_transport(transport: dict[str, object]) -> None:
    with pytest.raises(ValidationError, match="transport"):
        Proxy.model_validate_json(
            json.dumps(
                {
                    "address": "egress.example:8888",
                    "connect_handshake_timeout_seconds": 10,
                    "max_connect_refusal_body_bytes": 65536,
                    "transport": transport,
                }
            )
        )


@pytest.mark.parametrize(
    "address",
    [
        "egress.example",
        "egress.example:0",
        "egress.example:65536",
        "2001:db8::1:8888",
        "[name]:8888",
        "egress.example:8888/path",
        "egress.example :8888",
        "egress.example:8888\t",
    ],
)
def test_proxy_address_requires_exact_host_port(address: str) -> None:
    with pytest.raises(ValidationError, match="address"):
        Proxy.model_validate_json(
            json.dumps(
                {
                    "address": address,
                    "connect_handshake_timeout_seconds": 10,
                    "max_connect_refusal_body_bytes": 65536,
                    "transport": {
                        "mode": "tls",
                        "ca_file": "/ca",
                        "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k"},
                    },
                }
            )
        )


@pytest.mark.parametrize("invalid", [{}, {"limit": None}, {"limit": 0}, {"limit": -1}, {"limit": 1.5}, {"limit": "1"}])
@pytest.mark.parametrize(
    ("field", "nested"),
    [
        ("read_header_timeout_seconds", False),
        ("idle_timeout_seconds", False),
        ("connect_handshake_timeout_seconds", True),
        ("max_connect_refusal_body_bytes", True),
    ],
)
def test_proxy_limits_are_required_positive_integers(field: str, nested: bool, invalid: dict[str, object]) -> None:
    proxy = {
        "address": "egress.example:8888",
        "connect_handshake_timeout_seconds": 17,
        "max_connect_refusal_body_bytes": 4096,
        "transport": {"mode": "tls", "ca_file": "/ca", "auth": {"mode": "spiffe", "cert_file": "/c", "key_file": "/k"}},
    }
    settings = {"proxy": proxy, "read_header_timeout_seconds": 7, "idle_timeout_seconds": 42}
    Settings.model_validate_json(json.dumps(settings))
    values = proxy if nested else settings
    del values[field]
    if invalid:
        values[field] = invalid["limit"]
    with pytest.raises(ValidationError, match=field):
        Settings.model_validate_json(json.dumps(settings))


def test_server_only_is_omitted_for_existing_routes() -> None:
    normal = WorkloadRoute(upstream="actions:8443", server_uri="spiffe://agentplane/actions")
    public = WorkloadRoute(upstream="docs:8443", server_uri="spiffe://agentplane/docs", server_only=True)
    assert "server_only" not in normal.model_dump()
    assert public.model_dump()["server_only"] is True


def test_workload_route_rejects_per_route_tls_credentials() -> None:
    with pytest.raises(ValidationError):
        WorkloadRoute.model_validate(
            {
                "upstream": "notifications:8443",
                "server_uri": "spiffe://agentplane/notifications",
                "tls": {"cert_file": "/cert", "key_file": "/key", "ca_file": "/ca"},
            }
        )


def test_postgres_listener_is_optional_and_accepts_only_exact_addresses() -> None:
    proxy = Proxy(
        address="egress.example:8888",
        connect_handshake_timeout_seconds=10,
        max_connect_refusal_body_bytes=65536,
        transport=TLSProxyTransport(
            ca_file=Path("/ca"), auth=SpiffeProxyAuth(cert_file=Path("/cert"), key_file=Path("/key"))
        ),
    )
    settings = Settings(proxy=proxy, read_header_timeout_seconds=30, idle_timeout_seconds=120)
    assert settings.postgres_listen_address is None
    assert POSTGRES_LISTEN_ADDRESS == "127.0.0.1:15432"
    for address in (POSTGRES_LISTEN_ADDRESS, "0.0.0.0:15432", "[::]:15432", "fd:3"):
        configured = Settings(
            proxy=proxy, read_header_timeout_seconds=30, idle_timeout_seconds=120, postgres_listen_address=address
        )
        assert configured.postgres_listen_address == address
    for address in ("postgres", "postgres:0/path", "::1:15432", "[name]:15432", "127.0.0.1:65536", "fd:2"):
        with pytest.raises(ValidationError, match="PostgreSQL listener"):
            Settings(
                proxy=proxy, read_header_timeout_seconds=30, idle_timeout_seconds=120, postgres_listen_address=address
            )


if __name__ == "__main__":
    pytest_bazel.main()
