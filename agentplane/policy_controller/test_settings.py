from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.net.peertls.config import (
    ACTIONS_URI,
    EGRESS_PROXY_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    ClientTLS,
    ServerTLSListener,
)
from agentplane.policy_controller.settings import EnvironmentServicePeer, Settings, WorkloadRegistrationStore


def environment_service(
    server_uri: str = SANDBOX_CONTROLLER_URI, client_uri: str = POLICY_CONTROLLER_URI
) -> EnvironmentServicePeer:
    tls = ClientTLS(
        ca_file=Path("/test/ca.crt"),
        server_uri=server_uri,
        cert_file=Path("/test/tls.crt"),
        key_file=Path("/test/tls.key"),
        client_uri=client_uri,
    )
    return EnvironmentServicePeer(target="environments.test.invalid:8082", request_timeout_s=5, tls=tls)


def values(**overrides: Any) -> dict[str, Any]:
    return {
        "policy_namespace": "test-policies",
        "subject_namespaces": {"test-policies"},
        "accounts_namespace": "test-accounts",
        "grpc_tls": ServerTLSListener(listen=":8083", cert_file=Path("/test/tls.crt"), key_file=Path("/test/tls.key")),
        "environment_service": environment_service(),
        "database_max_connections": 8,
        "binding_sweep_interval_seconds": 60,
    } | overrides


def test_database_settings_render() -> None:
    dumped = Settings(**values()).model_dump(mode="json")
    assert "identity_store" not in dumped
    assert dumped["database_max_connections"] == 8
    assert "kubernetes_enabled" not in dumped
    assert "workload_reader_namespaces" not in dumped


def test_workload_reader_namespaces_are_sorted_and_scoped() -> None:
    settings = values(workload_issuer="test-issuer", workload_namespaces={"tools", "agents"})
    settings["grpc_tls"] = settings["grpc_tls"].model_copy(update={"client_ca_file": Path("/test/client-ca.crt")})
    settings["workload_reader_namespaces"] = {EGRESS_PROXY_URI: {"tools"}, LLM_INGRESS_URI: {"tools", "agents"}}
    dumped = Settings(**settings).model_dump(mode="json")
    assert dumped["workload_reader_namespaces"] == {EGRESS_PROXY_URI: ["tools"], LLM_INGRESS_URI: ["agents", "tools"]}

    invalid_scopes: tuple[dict[str, set[str]], ...] = ({LLM_INGRESS_URI: {"outside"}}, {LLM_INGRESS_URI: set()})
    for invalid_scope in invalid_scopes:
        with pytest.raises(ValidationError):
            Settings(**(settings | {"workload_reader_namespaces": invalid_scope}))


@pytest.mark.parametrize("writer", ["actions", "standing"])
def test_writer_scope_must_be_served_by_the_issuer(writer: str) -> None:
    settings = values(workload_issuer="test-issuer", workload_namespaces={"agents"})
    settings["grpc_tls"] = settings["grpc_tls"].model_copy(update={"client_ca_file": Path("/test/client-ca.crt")})
    settings["workload_writer_namespaces"] = {"sandbox_controller": ["agents"], writer: ["outside"]}
    with pytest.raises(ValidationError, match="workload writer scopes require issuer namespaces"):
        Settings(**settings)


def test_database_registrations_require_the_issuer() -> None:
    with pytest.raises(ValidationError, match="database workload_registrations requires workload_issuer"):
        Settings(**values(workload_registrations=WorkloadRegistrationStore.DATABASE))
    dumped = Settings(
        **values(
            workload_issuer="test-issuer",
            workload_namespaces={"agents"},
            workload_registrations=WorkloadRegistrationStore.DATABASE,
        )
    ).model_dump(mode="json")
    assert dumped["workload_registrations"] == "database"


def test_api_only_settings_render_without_kubernetes_namespaces() -> None:
    # Without EnvironmentService, its Sandbox checks fail.
    settings = values(kubernetes_enabled=False, environment_service=None)
    del settings["subject_namespaces"]
    del settings["accounts_namespace"]
    dumped = Settings(**settings).model_dump(mode="json")
    assert dumped["kubernetes_enabled"] is False
    assert "subject_namespaces" not in dumped
    assert "accounts_namespace" not in dumped

    with pytest.raises(ValidationError, match="Kubernetes settings require kubernetes_enabled"):
        Settings(**values(kubernetes_enabled=False))


@pytest.mark.parametrize("omitted", ["database_max_connections", "binding_sweep_interval_seconds"])
def test_required_setting_is_required(omitted: str) -> None:
    settings = values()
    del settings[omitted]
    with pytest.raises(ValidationError):
        Settings(**settings)


def test_unknown_key_and_retired_identity_store_are_rejected() -> None:
    with pytest.raises(ValidationError):
        Settings(**values(unknown="value"))
    with pytest.raises(ValidationError):
        Settings(**values(identity_store="database"))
    with pytest.raises(ValidationError):
        Settings(**values(workload_reader_services={EGRESS_PROXY_URI}))


@pytest.mark.parametrize(
    ("server_uri", "client_uri", "accepted"),
    [
        (SANDBOX_CONTROLLER_URI, POLICY_CONTROLLER_URI, True),
        (ACTIONS_URI, POLICY_CONTROLLER_URI, False),
        (SANDBOX_CONTROLLER_URI, ACTIONS_URI, False),
    ],
)
def test_environment_service_is_environments_reached_with_the_policy_controller_svid(
    server_uri: str, client_uri: str, accepted: bool
) -> None:
    if accepted:
        assert Settings(**values(environment_service=environment_service(server_uri, client_uri))).environment_service
    else:
        with pytest.raises(ValidationError):
            environment_service(server_uri, client_uri)


def test_kubernetes_mode_requires_environment_service() -> None:
    """Its owner checks read EnvironmentService."""
    with pytest.raises(ValidationError, match="Kubernetes mode requires environment_service"):
        Settings(**values(environment_service=None))


@pytest.mark.parametrize("connections", [0, 101])
def test_connection_limit_is_bounded(connections: int) -> None:
    with pytest.raises(ValidationError):
        Settings(**values(database_max_connections=connections))


@pytest.mark.parametrize("seconds", [0, 3601])
def test_sweep_interval_is_bounded(seconds: int) -> None:
    with pytest.raises(ValidationError):
        Settings(**values(binding_sweep_interval_seconds=seconds))


if __name__ == "__main__":
    pytest_bazel.main()
