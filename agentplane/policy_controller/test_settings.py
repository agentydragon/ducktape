from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.net.peertls.config import ServerTLSListener
from agentplane.policy_controller.settings import IdentityStore, Settings


def values(**overrides: Any) -> dict[str, Any]:
    return {
        "policy_namespace": "test-policies",
        "subject_namespaces": {"test-policies"},
        "accounts_namespace": "test-accounts",
        "grpc_tls": ServerTLSListener(listen=":8083", cert_file=Path("/test/tls.crt"), key_file=Path("/test/tls.key")),
        "identity_store": IdentityStore.DATABASE,
        "database_max_connections": 8,
        "binding_sweep_interval_seconds": 60,
    } | overrides


def test_database_settings_render() -> None:
    dumped = Settings(**values()).model_dump(mode="json")
    assert dumped["identity_store"] == "database"
    assert dumped["database_max_connections"] == 8
    assert "kubernetes_enabled" not in dumped


def test_api_only_settings_render_without_kubernetes_namespaces() -> None:
    settings = values(kubernetes_enabled=False)
    del settings["subject_namespaces"]
    del settings["accounts_namespace"]
    dumped = Settings(**settings).model_dump(mode="json")
    assert dumped["kubernetes_enabled"] is False
    assert "subject_namespaces" not in dumped
    assert "accounts_namespace" not in dumped

    with pytest.raises(ValidationError, match="Kubernetes settings require kubernetes_enabled"):
        Settings(**values(kubernetes_enabled=False))


@pytest.mark.parametrize("omitted", ["identity_store", "database_max_connections", "binding_sweep_interval_seconds"])
def test_required_setting_is_required(omitted: str) -> None:
    settings = values()
    del settings[omitted]
    with pytest.raises(ValidationError):
        Settings(**settings)


def test_unknown_key_and_unknown_store_are_rejected() -> None:
    with pytest.raises(ValidationError):
        Settings(**values(unknown="value"))
    with pytest.raises(ValidationError):
        Settings(**values(identity_store="etcd"))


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
