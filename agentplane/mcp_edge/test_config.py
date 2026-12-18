"""config.proto's cross-field rules hold under protovalidate-py, which checks the settings cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration
from google.protobuf.message import Message

from agentplane.identity.auth import listener_pb2
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with this module's config_pb2
from agentplane.mcp_edge import config_pb2

# Aliased: both packages name their schema module `config_pb2`.
from agentplane.net.peertls import config_pb2 as peertls_config
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI

_CA = "/etc/agentplane/ca/ca.crt"
_CLIENT_CA = "/etc/agentplane/tls/client-ca.crt"
_CERT = "/var/run/secrets/agentplane-mcp/tls.crt"
_KEY = "/var/run/secrets/agentplane-mcp/tls.key"


def _svid(server_uri: str, client_uri: str = MCP_EDGE_URI) -> peertls_config.ClientTLS:
    return peertls_config.ClientTLS(
        ca_file=_CA, server_uri=server_uri, cert_file=_CERT, key_file=_KEY, client_uri=client_uri
    )


def _policy_service(client_uri: str) -> peertls_config.PolicyServicePeer:
    return peertls_config.PolicyServicePeer(
        target="policy-controller:8443", tls=_svid(POLICY_CONTROLLER_URI, client_uri)
    )


def _listener(listen_address: str) -> listener_pb2.Listener:
    return listener_pb2.Listener(
        listen_address=listen_address,
        tls=listener_pb2.TLS(cert_file=_CERT, key_file=_KEY),
        spiffe=listener_pb2.SpiffeAuth(ca_file=_CLIENT_CA),
    )


def _settings(**overrides: object) -> config_pb2.Settings:
    """None clears a field."""
    settings = config_pb2.Settings(
        rpc=_listener("0.0.0.0:8443"),
        actions_target="actions:8080",
        docs_url="http://docs:8080",
        docs_timeout=Duration(seconds=10),
        policy_service=_policy_service(MCP_EDGE_URI),
        operator_oidc=operator_config_pb2.OperatorOidc(
            issuer="https://operator.invalid", audience="test-edge", jwks_uri="https://operator.invalid/jwks"
        ),
        identity_claims=config_pb2.IdentityClaims(
            mode="off", call_timeout=Duration(seconds=5), sync_period=Duration(seconds=60)
        ),
    )
    for name, value in overrides.items():
        if value is None:
            settings.ClearField(name)
        elif isinstance(value, Message):
            getattr(settings, name).CopyFrom(value)
        elif isinstance(value, list):
            getattr(settings, name).extend(value)
        else:
            setattr(settings, name, value)
    return settings


_OAUTH_FILE = {"oauth_file": "/etc/agentplane-mcp/oauth"}
_SERVER_TLS = peertls_config.ClientTLS(ca_file=_CA, server_uri=ACTIONS_URI)
_EDGE_SVID = _svid(ACTIONS_URI)
# CLEANUP(added 2026-12-18): drop the rpc_tls cases once rpc_tls is reserved.
_OPERATOR_LISTENER = peertls_config.ServerTLSListener(
    listen="0.0.0.0:8082", cert_file=_CERT, key_file=_KEY, client_ca_file=_CLIENT_CA
)
_LEGACY = {"rpc": None, "rpc_tls": _OPERATOR_LISTENER}


@pytest.mark.parametrize(
    "overrides",
    [
        pytest.param({}, id="no OAuth"),
        pytest.param({"operator_services": [APP_URI]}, id="operator services"),
        pytest.param({**_LEGACY, "operator_services": [APP_URI]}, id="legacy operator listener"),
        pytest.param({**_OAUTH_FILE, "actions_tls": _EDGE_SVID}, id="OAuth with edge SVID"),
    ],
)
def test_valid_settings(overrides: dict[str, object]) -> None:
    protovalidate.validate(_settings(**overrides))


@pytest.mark.parametrize(
    "overrides",
    [
        pytest.param(
            {
                "rpc": None,
                "rpc_tls": peertls_config.ServerTLSListener(listen="0.0.0.0:8443", cert_file=_CERT, key_file=_KEY),
                "operator_services": [APP_URI],
            },
            id="legacy operator services without client CA",
        ),
        pytest.param(_LEGACY, id="legacy client CA without operator services"),
        pytest.param({"rpc_tls": _OPERATOR_LISTENER}, id="both listener forms"),
        pytest.param({"rpc": None}, id="no listener"),
        pytest.param({"rpc": _listener("0.0.0.0:8081")}, id="shared listener"),
        pytest.param({"policy_service": _policy_service(APP_URI)}, id="policy caller is another service"),
        pytest.param(_OAUTH_FILE, id="OAuth without Action credential"),
        pytest.param({**_OAUTH_FILE, "actions_tls": _SERVER_TLS}, id="OAuth with server TLS only"),
        pytest.param({**_OAUTH_FILE, "actions_tls": _svid(ACTIONS_URI, APP_URI)}, id="OAuth with another SVID"),
    ],
)
def test_invalid_settings(overrides: dict[str, object]) -> None:
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(_settings(**overrides))


if __name__ == "__main__":
    pytest_bazel.main()
