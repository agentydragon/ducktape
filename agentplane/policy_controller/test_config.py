"""config.proto's rules hold under protovalidate-py, which checks the settings cdk8s renders.

config_test.go checks the same rules under protovalidate-go, and the workload reader scopes, which only Go checks.
"""

from typing import Any

import protovalidate
import pytest
import pytest_bazel
from google.protobuf import json_format

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    EGRESS_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.policy_controller import config_pb2

_RPC = {
    "listen_address": ":8083",
    "tls": {"cert_file": "/test/tls.crt", "key_file": "/test/tls.key"},
    "spiffe": {"ca_file": "/test/client-ca.crt"},
}
# CLEANUP(added 2026-12-18): drop the grpc_tls cases once grpc_tls is reserved.
_TLS = {"listen": ":8083", "cert_file": "/test/tls.crt", "key_file": "/test/tls.key"}
_TRUSTING_TLS = _TLS | {"client_ca_file": "/test/client-ca.crt"}


def _environment_service(server_uri: str = SANDBOX_CONTROLLER_URI, client_uri: str = POLICY_CONTROLLER_URI) -> Any:
    return {
        "target": "environments.test.invalid:8082",
        "request_timeout": "5s",
        "tls": {
            "ca_file": "/test/ca.crt",
            "server_uri": server_uri,
            "cert_file": "/test/tls.crt",
            "key_file": "/test/tls.key",
            "client_uri": client_uri,
        },
    }


_KUBERNETES: dict[str, Any] = {
    "subject_namespaces": ["test-policies"],
    "accounts_namespace": "test-accounts",
    "environment_service": _environment_service(),
}


def _settings(**overrides: Any) -> config_pb2.Settings:
    values = {
        "policy_namespace": "test-policies",
        "kubernetes": _KUBERNETES,
        "rpc": _RPC,
        "database_max_connections": 8,
        "binding_sweep_interval": "60s",
    }
    for key, value in overrides.items():
        if value is None:
            del values[key]
        else:
            values[key] = value
    return json_format.ParseDict(values, config_pb2.Settings())


_API_ONLY: dict[str, Any] = {"kubernetes": None}
_ISSUING: dict[str, Any] = {
    "kubernetes": _KUBERNETES | {"workload_issuance": {"issuer": "test-issuer", "namespaces": ["agents", "tools"]}}
}


@pytest.mark.parametrize(
    "overrides",
    [
        pytest.param({}, id="Kubernetes mode"),
        pytest.param(_API_ONLY, id="API only"),
        pytest.param(
            {"reader_services": [ACTIONS_URI], "claim_owner_kinds": {GATEWAY_SESSIONS_URI: "CLAIM_OWNER_KIND_SESSION"}},
            id="service callers",
        ),
        pytest.param(
            {"rpc": None, "grpc_tls": _TRUSTING_TLS, "reader_services": [ACTIONS_URI]},
            id="legacy service callers with client CA",
        ),
        pytest.param(
            _ISSUING
            | {
                "workload_reader_scopes": {
                    EGRESS_PROXY_URI: {"namespaces": ["tools"]},
                    LLM_INGRESS_URI: {"namespaces": ["agents", "tools"]},
                },
                "workload_writer_namespaces": {"sandbox_controller": ["agents"], "standing": ["tools"]},
            },
            id="workload issuance with scoped readers and writers",
        ),
    ],
)
def test_valid_settings(overrides: dict[str, Any]) -> None:
    assert [violation.proto for violation in protovalidate.collect_violations(_settings(**overrides))] == []


@pytest.mark.parametrize(
    "overrides",
    [
        pytest.param({"database_max_connections": None}, id="no connection limit"),
        pytest.param({"database_max_connections": 101}, id="connection limit too high"),
        pytest.param({"binding_sweep_interval": "0s"}, id="sweep interval too low"),
        pytest.param({"binding_sweep_interval": "3601s"}, id="sweep interval too high"),
        pytest.param({"kubernetes": _KUBERNETES | {"subject_namespaces": ["Agents"]}}, id="invalid namespace name"),
        pytest.param(
            {"kubernetes": _KUBERNETES | {"environment_service": None}},
            id="Kubernetes mode without environment_service",
        ),
        pytest.param(
            {"kubernetes": _KUBERNETES | {"accounts_namespace": None}}, id="Kubernetes mode without accounts_namespace"
        ),
        pytest.param(
            {"kubernetes": _KUBERNETES | {"environment_service": _environment_service(server_uri=ACTIONS_URI)}},
            id="EnvironmentService is another",
        ),
        pytest.param(
            {"kubernetes": _KUBERNETES | {"environment_service": _environment_service(client_uri=ACTIONS_URI)}},
            id="EnvironmentService caller",
        ),
        pytest.param(
            {"rpc": None, "grpc_tls": _TLS, "reader_services": [ACTIONS_URI]},
            id="legacy service callers without client CA",
        ),
        pytest.param({"grpc_tls": _TRUSTING_TLS}, id="both listener forms"),
        pytest.param({"rpc": None}, id="no listener"),
        pytest.param(
            {"claim_owner_kinds": {GATEWAY_SESSIONS_URI: "CLAIM_OWNER_KIND_UNSPECIFIED"}},
            id="unspecified claim owner kind",
        ),
        # health_probe_bind_address defaults to :8081.
        pytest.param({"rpc": _RPC | {"listen_address": ":8081"}}, id="gRPC on the health listener"),
        pytest.param(
            {"kubernetes": _KUBERNETES | {"workload_issuance": {"issuer": "test-issuer"}}},
            id="issuer without namespaces",
        ),
        pytest.param(
            _ISSUING | {"workload_reader_scopes": {LLM_INGRESS_URI: {"namespaces": ["other"]}}},
            id="reader scope outside the issuer namespaces",
        ),
        pytest.param(
            _ISSUING | {"workload_writer_namespaces": {"sandbox_controller": ["agents"], "actions": ["other"]}},
            id="writer outside",
        ),
        pytest.param(
            _ISSUING | {"workload_writer_namespaces": {"standing": ["agents"]}}, id="writers without the Sandbox scope"
        ),
    ],
)
def test_invalid_settings(overrides: dict[str, Any]) -> None:
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(_settings(**overrides))


if __name__ == "__main__":
    pytest_bazel.main()
