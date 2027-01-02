"""config.proto's cross-field rules hold under protovalidate-py, which checks what cdk8s renders."""

from collections.abc import Callable

import protovalidate
import pytest
import pytest_bazel
from google.protobuf import duration_pb2

from agentplane.controlplane.environments import config_pb2
from agentplane.identity.auth import delegation_pb2, listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_pb2

_CONTROLLER = "spiffe://agentplane/sandbox-controller"
_RESUME = "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment"
_FILES = peertls_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key", ca_file="/run/test/ca.crt")


def _settings() -> config_pb2.Settings:
    return config_pb2.Settings(
        runner_security=peertls_pb2.Security(insecure=peertls_pb2.Security.Insecure()),
        policy_service=peertls_pb2.PolicyServicePeer(
            target="policy-controller:8443",
            tls=peertls_pb2.ClientTLS(
                ca_file="/run/test/ca.crt",
                server_uri="spiffe://agentplane/policy-controller",
                cert_file="/run/test/tls.crt",
                key_file="/run/test/tls.key",
                client_uri=_CONTROLLER,
            ),
        ),
        identity_claims=config_pb2.IdentityClaims(disabled=config_pb2.IdentityClaims.Disabled()),
        namespace="test-environments",
        runtime_watch_heartbeat_timeout=duration_pb2.Duration(seconds=8),
        quiesce_timeout=duration_pb2.Duration(seconds=12),
        lifecycle_gateway_target="runtime-gateway.test.svc:8080",
        pod_setup_config_map="test-pod-setup",
        pod_node_selector_allowlist=config_pb2.PodNodeSelectorAllowlist(),
        runner_gateway_tls=peertls_pb2.ClientTLS(
            ca_file="/run/test/ca.crt",
            server_uri="spiffe://agentplane/session-dispatcher",
            cert_file="/run/test/tls.crt",
            key_file="/run/test/tls.key",
            client_uri=_CONTROLLER,
        ),
        record_store=config_pb2.RecordStore(database_max_connections=4),
        environment_service=config_pb2.EnvironmentService(
            policy_namespace="test-policy",
            environment_ownership_duration=duration_pb2.Duration(seconds=120),
            environment_writer_timeout=duration_pb2.Duration(seconds=45),
            minimum_idle_suspend_after=duration_pb2.Duration(seconds=60),
            service_operators=["spiffe://agentplane/app"],
            service_delegation=delegation_pb2.ServiceDelegation(
                actors=[delegation_pb2.ServiceDelegator(spiffe_id="spiffe://agentplane/actions")], methods=[_RESUME]
            ),
            runtime_proxy=config_pb2.RuntimeProxy(
                runner_security=peertls_pb2.Security(mtls=_FILES), liveness_timeout=duration_pb2.Duration(seconds=30)
            ),
        ),
    )


def _enabled_claims(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(
                request_timeout=duration_pb2.Duration(seconds=5), sync_interval=duration_pb2.Duration(seconds=60)
            )
        )
    )


def _no_environment_service(settings: config_pb2.Settings) -> None:
    settings.ClearField("environment_service")


def _ca_only_gateway_tls(settings: config_pb2.Settings) -> None:
    settings.runner_gateway_tls.CopyFrom(
        peertls_pb2.ClientTLS(ca_file="/run/test/ca.crt", server_uri="spiffe://agentplane/session-dispatcher")
    )


def _security_messages(settings: config_pb2.Settings) -> None:
    settings.runner_security.CopyFrom(peertls_pb2.Security(insecure=peertls_pb2.Security.Insecure()))
    settings.environment_service.runtime_proxy.runner_security.CopyFrom(peertls_pb2.Security(mtls=_FILES))


def test_runtime_gateway_settings() -> None:
    gateway = config_pb2.RuntimeGatewaySettings(
        rpc=listener_pb2.Listener(
            listen_address=":8083",
            tls=listener_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key"),
            spiffe=listener_pb2.SpiffeAuth(ca_file="/run/test/ca.crt"),
        ),
        environments_target="sessions.test.svc:8080",
        environments_tls=peertls_pb2.ClientTLS(
            ca_file="/run/test/ca.crt",
            server_uri="spiffe://agentplane/session-dispatcher",
            cert_file="/run/test/tls.crt",
            key_file="/run/test/tls.key",
            client_uri="spiffe://agentplane/runtime-proxy",
        ),
        runner_security=peertls_pb2.Security(mtls=_FILES),
        metrics_bind_address=":8080",
        health_probe_bind_address=":8081",
        max_reconnect_delay=duration_pb2.Duration(seconds=5),
        assignment_timeout=duration_pb2.Duration(seconds=30),
        runtime_heartbeat_timeout=duration_pb2.Duration(seconds=30),
        environments_min_connect_timeout=duration_pb2.Duration(seconds=20),
        http_read_header_timeout=duration_pb2.Duration(seconds=10),
        shutdown_timeout=duration_pb2.Duration(seconds=5),
    )
    protovalidate.validate(gateway)
    gateway.environments_tls.server_uri = "spiffe://agentplane/app"
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(gateway)
    gateway.environments_tls.server_uri = _CONTROLLER
    protovalidate.validate(gateway)
    gateway.environments_tls.client_uri = _CONTROLLER
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(gateway)
    gateway.environments_tls.client_uri = "spiffe://agentplane/runtime-proxy"
    gateway.runner_security.CopyFrom(peertls_pb2.Security(insecure=peertls_pb2.Security.Insecure()))
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(gateway)


def _short_ownership(settings: config_pb2.Settings) -> None:
    settings.environment_service.environment_ownership_duration.seconds = 30
    settings.environment_service.environment_writer_timeout.seconds = 10


@pytest.mark.parametrize(
    "change",
    [pytest.param(lambda settings: None, id="svid caller"), _enabled_claims, _security_messages, _short_ownership],
)
def test_valid_settings(change: Callable[[config_pb2.Settings], None]) -> None:
    settings = _settings()
    change(settings)
    protovalidate.validate(settings)


def _no_runner_gateway_caller(settings: config_pb2.Settings) -> None:
    settings.ClearField("runner_gateway_tls")


def _svid_of_another_role(settings: config_pb2.Settings) -> None:
    settings.runner_gateway_tls.client_uri = "spiffe://agentplane/app"


def _policy_service_of_another_role(settings: config_pb2.Settings) -> None:
    settings.policy_service.tls.client_uri = "spiffe://agentplane/app"


def _claims_without_state(settings: config_pb2.Settings) -> None:
    settings.identity_claims.ClearField("disabled")


def _claims_message_without_interval(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(request_timeout=duration_pb2.Duration(seconds=5))
        )
    )


def _pool_too_big(settings: config_pb2.Settings) -> None:
    settings.record_store.database_max_connections = 101


def _runner_security_without_transport(settings: config_pb2.Settings) -> None:
    settings.runner_security.ClearField("insecure")


def _mtls_without_tls(settings: config_pb2.Settings) -> None:
    settings.runner_security.mtls.SetInParent()


def _incomplete_tls_files(settings: config_pb2.Settings) -> None:
    settings.runner_security.CopyFrom(
        peertls_pb2.Security(mtls=peertls_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key"))
    )


def _files_and_socket(settings: config_pb2.Settings) -> None:
    settings.runner_security.mtls.CopyFrom(_FILES)
    settings.runner_security.mtls.workload_api_socket = "unix:///run/test/spire.sock"


def _runtime_proxy_mtls_without_files(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.runner_security.CopyFrom(
        peertls_pb2.Security(mtls=peertls_pb2.TLS(workload_api_socket="unix:///run/test/spire.sock"))
    )


def _runtime_proxy_without_liveness_timeout(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.ClearField("liveness_timeout")


def _foreign_delegated_method(settings: config_pb2.Settings) -> None:
    settings.environment_service.service_delegation.methods.append("/other.Service/Method")


def _ownership_within_two_writer_passes(settings: config_pb2.Settings) -> None:
    settings.environment_service.environment_ownership_duration.seconds = 90


def _unknown_service_caller(settings: config_pb2.Settings) -> None:
    settings.environment_service.service_operators.append("spiffe://agentplane/unknown")


def _repeated_service_caller(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.readers.extend(["spiffe://agentplane/app"] * 2)


@pytest.mark.parametrize(
    "change",
    [
        lambda settings: settings.ClearField("runtime_watch_heartbeat_timeout"),
        lambda settings: settings.runtime_watch_heartbeat_timeout.Clear(),
        lambda settings: settings.ClearField("quiesce_timeout"),
        lambda settings: settings.quiesce_timeout.FromSeconds(-1),
        _no_environment_service,
        lambda settings: settings.ClearField("lifecycle_gateway_target"),
        lambda settings: settings.ClearField("pod_setup_config_map"),
        lambda settings: settings.ClearField("pod_node_selector_allowlist"),
        lambda settings: settings.environment_service.ClearField("environment_ownership_duration"),
        lambda settings: settings.environment_service.ClearField("environment_writer_timeout"),
        lambda settings: settings.environment_service.ClearField("minimum_idle_suspend_after"),
        _ownership_within_two_writer_passes,
        _no_runner_gateway_caller,
        _ca_only_gateway_tls,
        _svid_of_another_role,
        _policy_service_of_another_role,
        _claims_without_state,
        _claims_message_without_interval,
        _pool_too_big,
        _runner_security_without_transport,
        _mtls_without_tls,
        _incomplete_tls_files,
        _files_and_socket,
        _runtime_proxy_mtls_without_files,
        _runtime_proxy_without_liveness_timeout,
        _foreign_delegated_method,
        _unknown_service_caller,
        _repeated_service_caller,
    ],
)
def test_invalid_settings(change: Callable[[config_pb2.Settings], None]) -> None:
    settings = _settings()
    change(settings)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize(
    ("entry", "valid"),
    [
        (config_pb2.PodNodeSelectorAllowlist.Values(values=["test-value"]), True),
        (config_pb2.PodNodeSelectorAllowlist.Values(any_value=True), True),
        (config_pb2.PodNodeSelectorAllowlist.Values(), False),
        (config_pb2.PodNodeSelectorAllowlist.Values(any_value=False), False),
        (config_pb2.PodNodeSelectorAllowlist.Values(values=["test-value"], any_value=True), False),
        (config_pb2.PodNodeSelectorAllowlist.Values(values=["not a label"]), False),
    ],
    ids=["exact", "any", "empty", "false", "both", "invalid-label"],
)
def test_pod_node_selector_value_modes(entry: config_pb2.PodNodeSelectorAllowlist.Values, valid: bool) -> None:
    settings = _settings()
    settings.pod_node_selector_allowlist.labels["placement.test.example/node"].CopyFrom(entry)
    if valid:
        protovalidate.validate(settings)
    else:
        with pytest.raises(protovalidate.ValidationError):
            protovalidate.validate(settings)


if __name__ == "__main__":
    pytest_bazel.main()
