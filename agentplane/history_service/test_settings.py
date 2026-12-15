"""History settings require live workload SVID trust."""

from typing import Any

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.history_service.settings import Settings
from agentplane.net.peertls.config import APP_URI, HISTORY_SERVICE_URI, POLICY_CONTROLLER_URI

_POLICY_SERVICE_TLS = {
    "ca_file": "/test/workload-ca.crt",
    "server_uri": POLICY_CONTROLLER_URI,
    "cert_file": "/test/history.crt",
    "key_file": "/test/history.key",
    "client_uri": HISTORY_SERVICE_URI,
}


def _settings_source(*, sampler_service_actor: str | None = None) -> dict[str, Any]:
    return {
        "policy_service": {"target": "test-policy-controller:8443", "tls": _POLICY_SERVICE_TLS},
        "rpc": {
            "listen_address": "0.0.0.0:8080",
            "tls": {"cert_file": "/test/history.crt", "key_file": "/test/history.key"},
            "auth": [{"mode": "spiffe", "ca_file": "/test/workload-ca.crt"}],
        },
        "ingress": {
            "writer_namespaces": ["test-agentplane"],
            "sampler_service_actor": sampler_service_actor,
            "commit_entry_limit": 128,
            "commit_byte_limit": 1 << 20,
            "frame_queue_limit": 16,
        },
    }


@pytest.mark.parametrize("key", ["commit_entry_limit", "commit_byte_limit", "frame_queue_limit"])
def test_ingress_limits_are_required_and_positive(key: str) -> None:
    source = _settings_source()
    del source["ingress"][key]
    with pytest.raises(ValidationError, match=key):
        Settings.model_validate(source)
    source["ingress"][key] = 0
    with pytest.raises(ValidationError, match=key):
        Settings.model_validate(source)


def test_prefix_protection_requires_explicit_sampler() -> None:
    source = _settings_source()
    assert "allow_sampler_protection" not in Settings.model_validate(source).model_dump()["ingress"]
    source["ingress"]["allow_sampler_protection"] = True
    with pytest.raises(ValidationError, match="requires sampler_service_actor"):
        Settings.model_validate(source)
    source["ingress"]["sampler_service_actor"] = "spiffe://agentplane/central-sampler"
    assert Settings.model_validate(source).ingress.allow_sampler_protection


def test_policy_service_is_required() -> None:
    source = _settings_source()
    del source["policy_service"]
    with pytest.raises(ValidationError):
        Settings.model_validate(source)


@pytest.mark.parametrize(
    ("key", "value"),
    [
        ("database_url", "postgresql://secret.invalid/history"),
        ("kubeconfig", "/run/legacy/kubeconfig"),
        ("resolve_workloads_via_policy_service", False),
    ],
)
def test_settings_reject_extra_keys(key: str, value: str | bool) -> None:
    source = _settings_source()
    source[key] = value
    with pytest.raises(ValidationError, match="Extra inputs are not permitted"):
        Settings.model_validate(source)


def test_service_callers_require_exact_service_ids() -> None:
    source = _settings_source()
    source["reader_service_callers"] = ["spiffe://agentplane/app", "spiffe://agentplane/actions"]
    source["service_delegation"] = {
        "actors": [{"spiffe_id": "spiffe://agentplane/actions"}],
        "methods": ["/agentplane.history_service.HistoryService/ReadSessionEvents"],
    }
    source["ingress"]["sampler_service_actor"] = "spiffe://agentplane/central-sampler"
    settings = Settings.model_validate(source)
    assert settings.reader_service_callers == {"spiffe://agentplane/app", "spiffe://agentplane/actions"}
    assert settings.service_delegation is not None
    assert settings.service_delegation.actors[0].spiffe_id == "spiffe://agentplane/actions"
    assert settings.ingress.sampler_service_actor == "spiffe://agentplane/central-sampler"

    for field, invalid in (
        ("reader_service_callers", ["spiffe://agentplane/agents/worker"]),
        ("service_delegation", {"actors": [{"spiffe_id": "spiffe://agentplane/agents/worker"}], "methods": ["x"]}),
    ):
        invalid_source = _settings_source()
        invalid_source[field] = invalid
        with pytest.raises(ValidationError):
            Settings.model_validate(invalid_source)


def test_rpc_auth_requires_a_spiffe_method() -> None:
    source = _settings_source()
    source["rpc"]["auth"] = []
    with pytest.raises(ValidationError) as rejected:
        Settings.model_validate(source)
    assert [error["loc"] for error in rejected.value.errors()] == [("rpc", "auth")]


def test_disabled_service_callers_are_absent_from_serialized_settings() -> None:
    settings = Settings.model_validate(_settings_source())
    serialized = settings.model_dump(mode="json")
    assert "reader_service_callers" not in serialized
    assert "service_delegation" not in serialized
    assert "sampler_service_actor" not in serialized["ingress"]
    assert "http_body_retention" not in serialized["ingress"]
    assert "http_body_gc_batch_size" not in serialized["ingress"]
    assert "http_body_gc_interval_s" not in serialized["ingress"]


@pytest.mark.parametrize("value", ["none", "indefinite", "24h", "7d", "30m", "60s"])
def test_http_body_retention_accepts_supported_values(value: str) -> None:
    source = _settings_source()
    source["ingress"]["http_body_retention"] = value
    assert Settings.model_validate(source).ingress.http_body_retention == value


@pytest.mark.parametrize("value", ["", "0s", "-1h", "1.5h", "1d2h", "1w", "9223372036854775807d"])
def test_http_body_retention_rejects_invalid_values(value: str) -> None:
    source = _settings_source()
    source["ingress"]["http_body_retention"] = value
    with pytest.raises(ValidationError):
        Settings.model_validate(source)


def test_http_body_gc_controls_are_optional_and_bounded() -> None:
    source = _settings_source()
    source["ingress"].update(http_body_gc_batch_size=64, http_body_gc_interval_s=1.5)
    configured = Settings.model_validate(source)
    assert configured.ingress.http_body_gc_batch_size == 64
    assert configured.ingress.http_body_gc_interval_s == 1.5

    for controls in (
        {"http_body_gc_batch_size": 0},
        {"http_body_gc_batch_size": 1001},
        {"http_body_gc_interval_s": 0},
        {"http_body_gc_interval_s": 0.0005},
        {"http_body_gc_interval_s": float("nan")},
        {"http_body_gc_interval_s": float("inf")},
        {"http_body_gc_interval_s": 86401},
    ):
        invalid = _settings_source()
        invalid["ingress"].update(controls)
        with pytest.raises(ValidationError):
            Settings.model_validate(invalid)


@pytest.mark.parametrize("value", [float("nan"), float("inf"), 1e100, 1e-10])
def test_fold_interval_fits_time_duration(value: float) -> None:
    with pytest.raises(ValidationError):
        Settings.model_validate({**_settings_source(), "fold_interval_s": value})


def test_policy_service_is_reached_as_history() -> None:
    source = _settings_source()
    assert Settings.model_validate(source).model_dump(mode="json")["policy_service"]["target"] == (
        "test-policy-controller:8443"
    )
    source["policy_service"] = {
        "target": "test-policy-controller:8443",
        "tls": {**_POLICY_SERVICE_TLS, "client_uri": APP_URI},
    }
    with pytest.raises(ValidationError):
        Settings.model_validate(source)


def test_file_settings_do_not_read_static_environment_overrides(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AGENTPLANE_HISTORY_SERVICE_WATCH_LEASE_S", "1")
    settings = Settings.model_validate(_settings_source())
    assert settings.watch_lease_s == 300


if __name__ == "__main__":
    pytest_bazel.main()
