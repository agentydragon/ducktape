"""config.proto's rules hold under protovalidate-py, which checks what cdk8s renders."""

from collections.abc import Callable
from datetime import timedelta

import protovalidate
import pytest
import pytest_bazel

from agentplane.history_service import config_pb2
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2


def _settings() -> config_pb2.Settings:
    return config_pb2.Settings(
        rpc=listener_pb2.Listener(
            listen_address="0.0.0.0:8080",
            tls=listener_pb2.TLS(cert_file="/test/history.crt", key_file="/test/history.key"),
            auth=[listener_pb2.Auth(mode="spiffe", ca_file="/test/workload-ca.crt")],
        ),
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target="test-policy-controller:8443",
            tls=peertls_config_pb2.ClientTLS(
                ca_file="/test/workload-ca.crt",
                server_uri="spiffe://agentplane/policy-controller",
                cert_file="/test/history.crt",
                key_file="/test/history.key",
                client_uri="spiffe://agentplane/history-ingress",
            ),
        ),
        ingress=config_pb2.Ingress(
            writer_namespaces=["test-agentplane"],
            commit_entry_limit=128,
            commit_byte_limit=1 << 20,
            frame_queue_limit=16,
        ),
    )


def _set_sampler(settings: config_pb2.Settings) -> None:
    settings.ingress.sampler_service_actor = "spiffe://agentplane/central-sampler"
    settings.ingress.allow_sampler_protection = True


def _set_retention(value: str) -> Callable[[config_pb2.Settings], None]:
    def apply(settings: config_pb2.Settings) -> None:
        settings.ingress.http_body_retention = value

    return apply


def _retain_indefinitely(settings: config_pb2.Settings) -> None:
    settings.ingress.retain_http_bodies.indefinite.SetInParent()


def _retain_for_a_week(settings: config_pb2.Settings) -> None:
    settings.ingress.retain_http_bodies.duration.FromTimedelta(timedelta(days=7))


def _spiffe_listener(settings: config_pb2.Settings) -> None:
    settings.rpc.ClearField("auth")
    settings.rpc.spiffe.CopyFrom(listener_pb2.SpiffeAuth(ca_file="/test/workload-ca.crt"))


@pytest.mark.parametrize(
    "change",
    [
        pytest.param(lambda settings: None, id="required only"),
        pytest.param(_set_sampler, id="protection with sampler"),
        pytest.param(_spiffe_listener, id="spiffe listener message"),
        *(
            pytest.param(_set_retention(value), id=f"retention {value}")
            for value in ("none", "indefinite", "24h", "7d")
        ),
        pytest.param(_retain_indefinitely, id="retain indefinitely"),
        pytest.param(_retain_for_a_week, id="retain for a week"),
    ],
)
def test_valid_settings(change: Callable[[config_pb2.Settings], None]) -> None:
    settings = _settings()
    change(settings)
    protovalidate.validate(settings)


def _protection_without_sampler(settings: config_pb2.Settings) -> None:
    settings.ingress.allow_sampler_protection = True


def _policy_service_as_app(settings: config_pb2.Settings) -> None:
    settings.policy_service.tls.client_uri = "spiffe://agentplane/app"


def _agent_reader(settings: config_pb2.Settings) -> None:
    settings.reader_service_callers.append("spiffe://agentplane/agents/worker")


def _nan_fold_interval(settings: config_pb2.Settings) -> None:
    settings.fold_interval_s = float("nan")


def _both_retention_forms(settings: config_pb2.Settings) -> None:
    settings.ingress.http_body_retention = "indefinite"
    _retain_indefinitely(settings)


def _both_listener_auth_forms(settings: config_pb2.Settings) -> None:
    settings.rpc.spiffe.CopyFrom(listener_pb2.SpiffeAuth(ca_file="/test/workload-ca.crt"))


@pytest.mark.parametrize(
    "change",
    [
        pytest.param(_protection_without_sampler, id="protection without sampler"),
        pytest.param(_policy_service_as_app, id="policy service as another caller"),
        pytest.param(_agent_reader, id="agent identity as reader service"),
        pytest.param(_nan_fold_interval, id="NaN fold interval"),
        pytest.param(_both_retention_forms, id="both retention forms"),
        pytest.param(_both_listener_auth_forms, id="spiffe beside auth"),
        *(pytest.param(_set_retention(value), id=f"retention {value!r}") for value in ("", "0s", "1.5h", "1d2h", "1w")),
    ],
)
def test_invalid_settings(change: Callable[[config_pb2.Settings], None]) -> None:
    settings = _settings()
    change(settings)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


if __name__ == "__main__":
    pytest_bazel.main()
