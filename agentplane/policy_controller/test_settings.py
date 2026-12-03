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


def test_watch_recheck_interval_renders_only_if_explicitly_configured() -> None:
    assert "watch_recheck_interval_seconds" not in Settings(**values()).model_dump(mode="json")
    configured = Settings(**values(watch_recheck_interval_seconds=2)).model_dump(mode="json")
    assert configured["watch_recheck_interval_seconds"] == 2


@pytest.mark.parametrize("seconds", [0, 3601])
def test_watch_recheck_interval_is_bounded(seconds: int) -> None:
    with pytest.raises(ValidationError):
        Settings(**values(watch_recheck_interval_seconds=seconds))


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
