"""The opt-in receiver settings preserve the existing deployment contract."""

import pytest
import pytest_bazel
from pydantic import ValidationError

from agentplane.environments.settings import EnvironmentService, RuntimeProxy, Settings
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, POLICY_CONTROLLER_URI, SANDBOX_CONTROLLER_URI


def receiver_settings() -> dict[str, object]:
    return {
        "rpc": {
            "listen_address": ":8082",
            "tls": {"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key"},
            "auth": [{"mode": "spiffe", "ca_file": "/run/test/ca.crt"}],
        },
        "policy_namespace": "test-policy",
        "service_operators": ["spiffe://agentplane/app"],
        "service_delegation": {
            "actors": [{"spiffe_id": "spiffe://agentplane/actions"}],
            "methods": ["/agentplane.environments.v1.EnvironmentService/ResumeEnvironment"],
        },
    }


def controller_settings() -> dict[str, object]:
    return {
        "namespace": "test-environments",
        "runner_security": {"mode": "insecure"},
        "runner_gateway_target": "runner-gateway.test.svc:8080",
        "runner_gateway_token_file": "/run/test/token",
        "identity_claims": {"mode": "disabled"},
    }


def policy_service(*, target: str = "policy-controller:8443", **tls: object) -> dict[str, object]:
    return {
        "target": target,
        "tls": {
            "ca_file": "/run/test/ca.crt",
            "server_uri": POLICY_CONTROLLER_URI,
            "cert_file": "/run/test/tls.crt",
            "key_file": "/run/test/tls.key",
            "client_uri": SANDBOX_CONTROLLER_URI,
        }
        | tls,
    }


def test_omitted_opt_in_blocks_add_no_deployment_key() -> None:
    settings = Settings.model_validate(controller_settings() | {"policy_service": policy_service()})
    assert settings.environment_service is None
    assert {"environment_service", "record_store"}.isdisjoint(settings.model_dump(mode="json"))


def test_policy_service_is_rendered_with_or_without_the_environment_service() -> None:
    settings = Settings.model_validate(
        controller_settings() | {"environment_service": receiver_settings(), "policy_service": policy_service()}
    )
    assert settings.model_dump(mode="json")["policy_service"]["tls"]["client_uri"] == SANDBOX_CONTROLLER_URI


@pytest.mark.parametrize(
    "settings",
    [
        {},
        {"environment_service": receiver_settings()},
        {"environment_service": receiver_settings(), "policy_service": policy_service(target="")},
        {"environment_service": receiver_settings(), "policy_service": policy_service(client_uri=APP_URI)},
        {"environment_service": receiver_settings(), "policy_service": policy_service(server_uri=ACTIONS_URI)},
        {
            "environment_service": receiver_settings(),
            "policy_service": policy_service(cert_file=None, key_file=None, client_uri=None),
        },
    ],
    ids=["no-policy-service-alone", "no-policy-service", "no-target", "another-caller", "another-server", "no-svid"],
)
def test_policy_service_rejects_incomplete_or_foreign_peers(settings: dict[str, object]) -> None:
    with pytest.raises(ValidationError):
        Settings.model_validate(controller_settings() | settings)


def test_identity_claims_is_required_and_rejects_partial_blocks() -> None:
    base = controller_settings() | {"policy_service": policy_service()}
    del base["identity_claims"]
    with pytest.raises(ValidationError):
        Settings.model_validate(base)
    for claims in (
        {"mode": "disabled", "sync_interval_s": 60},
        {"mode": "enabled"},
        {"mode": "enabled", "request_timeout_s": 5},
        {"mode": "enabled", "request_timeout_s": 0, "sync_interval_s": 60},
        {"mode": "maybe"},
    ):
        with pytest.raises(ValidationError):
            Settings.model_validate(base | {"identity_claims": claims})
    enabled = {"mode": "enabled", "request_timeout_s": 5, "sync_interval_s": 60}
    assert (
        Settings.model_validate(base | {"identity_claims": enabled}).model_dump(mode="json")["identity_claims"]
        == enabled
    )


def test_record_store_serves_reads_only_with_the_environment_service() -> None:
    base = controller_settings() | {"policy_service": policy_service()}
    record_store = {"database_max_connections": 4, "sweep_interval_s": 300, "serve_reads": True}
    serving = Settings.model_validate(
        base | {"environment_service": receiver_settings(), "record_store": record_store}
    ).model_dump(mode="json")
    assert serving["record_store"]["serve_reads"] is True
    with pytest.raises(ValidationError):
        Settings.model_validate(base | {"record_store": record_store})


def test_template_writers_need_the_record_store() -> None:
    base = controller_settings() | {"policy_service": policy_service()}
    writing = {"environment_service": receiver_settings() | {"template_writers": ["spiffe://agentplane/app"]}}
    record_store = {"database_max_connections": 4, "sweep_interval_s": 300}
    rendered = Settings.model_validate(base | writing | {"record_store": record_store}).model_dump(mode="json")
    assert rendered["environment_service"]["template_writers"] == ["spiffe://agentplane/app"]
    with pytest.raises(ValidationError):
        Settings.model_validate(base | writing)


@pytest.mark.parametrize(
    ("record_store", "valid"),
    [
        ({"serve_reads": True, "authoritative": True}, True),
        ({"authoritative": True}, False),
        ({"serve_reads": True, "authoritative": True, "sweep_interval_s": 300}, False),
        ({"serve_reads": True}, False),
    ],
)
def test_authoritative_record_store_serves_reads_without_a_mirror(record_store: dict[str, object], valid: bool) -> None:
    settings = controller_settings() | {
        "policy_service": policy_service(),
        "environment_service": receiver_settings(),
        "record_store": {"database_max_connections": 4} | record_store,
    }
    if valid:
        assert Settings.model_validate(settings).model_dump(mode="json")["record_store"]["authoritative"] is True
    else:
        with pytest.raises(ValidationError):
            Settings.model_validate(settings)


def test_runtime_proxy_omission_does_not_add_a_deployment_key() -> None:
    receiver = EnvironmentService.model_validate(receiver_settings())
    assert receiver.runtime_proxy is None
    assert "runtime_proxy" not in receiver.model_dump(mode="json")


@pytest.mark.parametrize(
    "settings",
    [
        {},
        {"runner_security": {"mode": "unsupported"}},
        {"runner_security": {"mode": "insecure"}, "audience": "obsolete"},
        {"runner_security": {"mode": "insecure"}, "unknown": True},
    ],
)
def test_runtime_proxy_rejects_incomplete_or_unknown_settings(settings: dict[str, object]) -> None:
    with pytest.raises(ValidationError):
        RuntimeProxy.model_validate(settings)


@pytest.mark.parametrize("field", ["readers", "session_callers", "controller_callers", "executor_callers"])
def test_runtime_proxy_rejects_unknown_service_callers(field: str) -> None:
    RuntimeProxy.model_validate({"runner_security": {"mode": "insecure"}, field: ["spiffe://agentplane/app"]})
    with pytest.raises(ValidationError):
        RuntimeProxy.model_validate({"runner_security": {"mode": "insecure"}, field: ["spiffe://agentplane/unknown"]})


@pytest.mark.parametrize(
    "updates",
    [
        {"rpc": {"listen_address": ":8082", "auth": [{"mode": "kubernetes_bearer", "audiences": ["test-dispatcher"]}]}},
        {"service_operators": ["spiffe://agentplane/unknown"]},
        {
            "service_delegation": {
                "actors": [{"spiffe_id": "spiffe://agentplane/actions", "connection_provenance": True}],
                "methods": ["/agentplane.environments.v1.EnvironmentService/ResumeEnvironment"],
            }
        },
        {
            "service_delegation": {
                "actors": [{"spiffe_id": "spiffe://agentplane/actions"}],
                "methods": ["/other.Service/ResumeEnvironment"],
            }
        },
        {"unknown": True},
    ],
)
def test_receiver_rejects_unreviewed_authentication(updates: dict[str, object]) -> None:
    settings = receiver_settings() | updates
    with pytest.raises(ValidationError):
        EnvironmentService.model_validate(settings)


if __name__ == "__main__":
    pytest_bazel.main()
