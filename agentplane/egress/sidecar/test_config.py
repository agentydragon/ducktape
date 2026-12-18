"""config.proto's rules hold under protovalidate-py, which checks the settings cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration

from agentplane.egress.sidecar.config_pb2 import (
    PlatformRoute,
    PlatformRoutes,
    Proxy,
    ProxyAuth,
    ProxyTransport,
    RouteTransport,
    Settings,
    WorkloadRoute,
)


def _transport() -> ProxyTransport:
    return ProxyTransport(mode="tls", ca_file="/ca", auth=ProxyAuth(mode="spiffe", cert_file="/cert", key_file="/key"))


def _proxy() -> Proxy:
    return Proxy(
        address="egress.example:8888",
        transport=_transport(),
        connect_handshake_timeout=Duration(seconds=10),
        max_connect_refusal_body_bytes=65536,
    )


def _route(
    prefix: str = "/rules.Service/",
    mode: str = "plaintext",
    token_file: str | None = None,
    server_uri: str | None = None,
) -> PlatformRoute:
    return PlatformRoute(
        service_prefixes=[prefix],
        upstream="rules.test:8081",
        transport=RouteTransport(mode=mode, token_file=token_file, server_uri=server_uri),
    )


def _settings() -> Settings:
    return Settings(
        proxy=_proxy(),
        read_header_timeout=Duration(seconds=30),
        idle_timeout=Duration(seconds=120),
        workload_routes={
            "docs.test:8443": WorkloadRoute(
                upstream="docs.test:8443", server_uri="spiffe://agentplane/docs", server_only=True
            )
        },
        platform_routes=PlatformRoutes(
            listen_address="127.0.0.1:3130",
            routes={
                "telemetry": _route("/telemetry.Service/", mode="plaintext", token_file="/token"),
                "rules": _route(mode="tls_connect", server_uri="spiffe://agentplane/egress-proxy"),
            },
        ),
        postgres_listen_address="fd:3",
    )


def test_valid_settings_pass() -> None:
    protovalidate.validate(_settings())


def test_proxy_transport_and_auth_modes_are_optional() -> None:
    settings = _settings()
    settings.proxy.transport.ClearField("mode")
    settings.proxy.transport.auth.ClearField("mode")
    protovalidate.validate(settings)


@pytest.mark.parametrize(
    "transport",
    [
        ProxyTransport(mode="plaintext", ca_file="/ca", auth=ProxyAuth(mode="spiffe", cert_file="/c", key_file="/k")),
        ProxyTransport(mode="tls", auth=ProxyAuth(mode="spiffe", cert_file="/c", key_file="/k")),
        ProxyTransport(mode="tls", ca_file="relative", auth=ProxyAuth(mode="spiffe", cert_file="/c", key_file="/k")),
        ProxyTransport(mode="tls", ca_file="/ca", auth=ProxyAuth(mode="spiffe", cert_file="relative", key_file="/k")),
        ProxyTransport(mode="tls", ca_file="/ca", auth=ProxyAuth(mode="spiffe", cert_file="/c")),
        ProxyTransport(mode="tls", ca_file="/ca", auth=ProxyAuth(mode="token", cert_file="/c", key_file="/k")),
        ProxyTransport(mode="tls", ca_file="/ca"),
    ],
)
def test_rejects_invalid_proxy_transport(transport: ProxyTransport) -> None:
    settings = _settings()
    settings.proxy.transport.CopyFrom(transport)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize("field", ["read_header_timeout", "idle_timeout"])
@pytest.mark.parametrize("seconds", [None, 0, -1])
def test_timeouts_are_required_positive(field: str, seconds: int | None) -> None:
    settings = _settings()
    settings.ClearField(field)
    if seconds is not None:
        if field == "read_header_timeout":
            settings.read_header_timeout.CopyFrom(Duration(seconds=seconds))
        else:
            settings.idle_timeout.CopyFrom(Duration(seconds=seconds))
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize("seconds", [None, 0, -1])
def test_connect_handshake_timeout_is_required_positive(seconds: int | None) -> None:
    settings = _settings()
    settings.proxy.ClearField("connect_handshake_timeout")
    if seconds is not None:
        settings.proxy.connect_handshake_timeout.CopyFrom(Duration(seconds=seconds))
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize("value", [None, 0, -1])
def test_max_connect_refusal_body_bytes_is_required_positive(value: int | None) -> None:
    settings = _settings()
    if value is None:
        settings.proxy.ClearField("max_connect_refusal_body_bytes")
    else:
        settings.proxy.max_connect_refusal_body_bytes = value
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize(
    "route",
    [
        _route(mode="http"),
        _route(mode="plaintext", token_file="token"),
        _route(mode="plaintext", server_uri="spiffe://agentplane/egress-proxy"),
        _route(mode="tls_connect"),
        _route(mode="tls_connect", server_uri="spiffe://agentplane/egress-proxy", token_file="/token"),
        _route("rules.Service"),
        _route("/rules/Service/"),
        _route("/"),
        PlatformRoute(upstream="rules.test:8081", transport=RouteTransport(mode="plaintext")),
        PlatformRoute(service_prefixes=["/rules.Service/"], transport=RouteTransport(mode="plaintext")),
        PlatformRoute(service_prefixes=["/rules.Service/"], upstream="rules.test:8081"),
    ],
)
def test_rejects_invalid_platform_route(route: PlatformRoute) -> None:
    settings = _settings()
    settings.platform_routes.routes["bad"].CopyFrom(route)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


def test_route_transport_messages_are_valid() -> None:
    settings = _settings()
    settings.platform_routes.routes["telemetry"].transport.CopyFrom(
        RouteTransport(plaintext=RouteTransport.Plaintext(token_file="/token"))
    )
    settings.platform_routes.routes["rules"].transport.CopyFrom(
        RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri="spiffe://agentplane/egress-proxy"))
    )
    protovalidate.validate(settings)


@pytest.mark.parametrize(
    "transport",
    [
        RouteTransport(mode="plaintext", plaintext=RouteTransport.Plaintext()),
        RouteTransport(plaintext=RouteTransport.Plaintext(), token_file="/token"),
        RouteTransport(tls_connect=RouteTransport.TlsConnect()),
        RouteTransport(),
    ],
)
def test_rejects_mixed_or_incomplete_route_transport(transport: RouteTransport) -> None:
    settings = _settings()
    settings.platform_routes.routes["rules"].transport.CopyFrom(transport)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


def test_service_prefixes_are_unique_across_routes() -> None:
    settings = _settings()
    settings.platform_routes.routes["copy"].CopyFrom(_route("/telemetry.Service/"))
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


def test_routes_require_a_listener() -> None:
    settings = _settings()
    settings.platform_routes.ClearField("listen_address")
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)
    settings.platform_routes.routes.clear()
    protovalidate.validate(settings)


@pytest.mark.parametrize("route", [WorkloadRoute(upstream="docs.test:8443"), WorkloadRoute(server_uri="spiffe://a/b")])
def test_workload_route_requires_upstream_and_server_uri(route: WorkloadRoute) -> None:
    settings = _settings()
    settings.workload_routes["bad.test:443"].CopyFrom(route)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


if __name__ == "__main__":
    pytest_bazel.main()
