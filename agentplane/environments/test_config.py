"""config.proto's cross-field rules hold under protovalidate-py, which checks what cdk8s renders."""

from collections.abc import Callable

import protovalidate
import pytest
import pytest_bazel
from google.protobuf import duration_pb2

from agentplane.environments import config_pb2
from agentplane.identity.auth import delegation_pb2, listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_pb2

_CONTROLLER = "spiffe://agentplane/sandbox-controller"
_RESUME = "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment"
_FILES = peertls_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key", ca_file="/run/test/ca.crt")


def _settings() -> config_pb2.Settings:
    return config_pb2.Settings(
        runner_security=peertls_pb2.Security(mode="insecure"),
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
        identity_claims=config_pb2.IdentityClaims(mode="disabled"),
        namespace="test-environments",
        runner_gateway_target="runner-gateway.test.svc:8080",
        runner_gateway_tls=peertls_pb2.ClientTLS(
            ca_file="/run/test/ca.crt",
            server_uri="spiffe://agentplane/session-dispatcher",
            cert_file="/run/test/tls.crt",
            key_file="/run/test/tls.key",
            client_uri=_CONTROLLER,
        ),
        record_store=config_pb2.RecordStore(database_max_connections=4),
        environment_service=config_pb2.EnvironmentService(
            rpc=listener_pb2.Listener(
                listen_address=":8082",
                tls=listener_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key"),
                auth=[listener_pb2.Auth(mode="spiffe", ca_file="/run/test/ca.crt")],
            ),
            policy_namespace="test-policy",
            service_operators=["spiffe://agentplane/app"],
            service_delegation=delegation_pb2.ServiceDelegation(
                actors=[delegation_pb2.ServiceDelegator(spiffe_id="spiffe://agentplane/actions")], methods=[_RESUME]
            ),
            runtime_proxy=config_pb2.RuntimeProxy(runner_security=peertls_pb2.Security(mode="mtls", tls=_FILES)),
        ),
    )


def _enabled_claims(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(
            mode="enabled",
            request_timeout=duration_pb2.Duration(seconds=5),
            sync_interval=duration_pb2.Duration(seconds=60),
        )
    )


def _enabled_claims_message(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(
                request_timeout=duration_pb2.Duration(seconds=5), sync_interval=duration_pb2.Duration(seconds=60)
            )
        )
    )


def _disabled_claims_message(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(config_pb2.IdentityClaims(disabled=config_pb2.IdentityClaims.Disabled()))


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
        environments_target="environments.test.svc:8082",
        environments_tls=peertls_pb2.ClientTLS(
            ca_file="/run/test/ca.crt",
            server_uri=_CONTROLLER,
            cert_file="/run/test/tls.crt",
            key_file="/run/test/tls.key",
            client_uri="spiffe://agentplane/runtime-proxy",
        ),
        runner_security=peertls_pb2.Security(mtls=_FILES),
        metrics_bind_address=":8080",
        health_probe_bind_address=":8081",
        reconnect_delay=duration_pb2.Duration(seconds=5),
        assignment_timeout=duration_pb2.Duration(seconds=30),
    )
    protovalidate.validate(gateway)
    gateway.environments_tls.client_uri = _CONTROLLER
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(gateway)
    gateway.environments_tls.client_uri = "spiffe://agentplane/runtime-proxy"
    gateway.runner_security.CopyFrom(peertls_pb2.Security(insecure=peertls_pb2.Security.Insecure()))
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(gateway)


@pytest.mark.parametrize(
    "change",
    [
        pytest.param(lambda settings: None, id="svid caller"),
        _enabled_claims,
        _enabled_claims_message,
        _disabled_claims_message,
        _no_environment_service,
        _security_messages,
    ],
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


def _disabled_claims_with_a_limit(settings: config_pb2.Settings) -> None:
    settings.identity_claims.sync_interval.CopyFrom(duration_pb2.Duration(seconds=60))


def _enabled_claims_with_one_limit(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(mode="enabled", request_timeout=duration_pb2.Duration(seconds=5))
    )


def _claims_mode_beside_message(settings: config_pb2.Settings) -> None:
    settings.identity_claims.disabled.SetInParent()


def _claims_message_without_interval(settings: config_pb2.Settings) -> None:
    settings.identity_claims.CopyFrom(
        config_pb2.IdentityClaims(
            enabled=config_pb2.IdentityClaims.Enabled(request_timeout=duration_pb2.Duration(seconds=5))
        )
    )


def _pool_too_big(settings: config_pb2.Settings) -> None:
    settings.record_store.database_max_connections = 101


def _insecure_with_tls(settings: config_pb2.Settings) -> None:
    settings.runner_security.CopyFrom(peertls_pb2.Security(mode="insecure", tls=_FILES))


def _mtls_without_tls(settings: config_pb2.Settings) -> None:
    settings.runner_security.CopyFrom(peertls_pb2.Security(mode="mtls"))


def _incomplete_tls_files(settings: config_pb2.Settings) -> None:
    settings.runner_security.CopyFrom(
        peertls_pb2.Security(
            mode="mtls", tls=peertls_pb2.TLS(cert_file="/run/test/tls.crt", key_file="/run/test/tls.key")
        )
    )


def _files_and_socket(settings: config_pb2.Settings) -> None:
    settings.runner_security.tls.workload_api_socket = "unix:///run/test/spire.sock"
    settings.runner_security.mode = "mtls"
    settings.runner_security.tls.MergeFrom(_FILES)


def _runtime_proxy_without_files(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.runner_security.tls.CopyFrom(
        peertls_pb2.TLS(workload_api_socket="unix:///run/test/spire.sock")
    )


def _runtime_proxy_mtls_without_files(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.runner_security.CopyFrom(
        peertls_pb2.Security(mtls=peertls_pb2.TLS(workload_api_socket="unix:///run/test/spire.sock"))
    )


def _mode_beside_insecure(settings: config_pb2.Settings) -> None:
    settings.runner_security.insecure.SetInParent()


def _foreign_delegated_method(settings: config_pb2.Settings) -> None:
    settings.environment_service.service_delegation.methods.append("/other.Service/Method")


def _unknown_service_caller(settings: config_pb2.Settings) -> None:
    settings.environment_service.service_operators.append("spiffe://agentplane/unknown")


def _repeated_service_caller(settings: config_pb2.Settings) -> None:
    settings.environment_service.runtime_proxy.readers.extend(["spiffe://agentplane/app"] * 2)


@pytest.mark.parametrize(
    "change",
    [
        _no_runner_gateway_caller,
        _ca_only_gateway_tls,
        _svid_of_another_role,
        _policy_service_of_another_role,
        _disabled_claims_with_a_limit,
        _enabled_claims_with_one_limit,
        _claims_mode_beside_message,
        _claims_message_without_interval,
        _pool_too_big,
        _insecure_with_tls,
        _mtls_without_tls,
        _incomplete_tls_files,
        _files_and_socket,
        _runtime_proxy_without_files,
        _runtime_proxy_mtls_without_files,
        _mode_beside_insecure,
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


if __name__ == "__main__":
    pytest_bazel.main()
