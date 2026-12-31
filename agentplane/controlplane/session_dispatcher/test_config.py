"""config.proto's cross-field rules hold under protovalidate-py, which checks the settings cdk8s renders."""

from collections.abc import Callable
from typing import Any

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration

from agentplane.controlplane.session_dispatcher import config_pb2
from agentplane.identity.auth import delegation_pb2, listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2
from agentplane.postgres.background import testing as background_testing
from agentplane.proto.database_pool_pb2 import DatabasePool

_SESSIONS_URI = "spiffe://agentplane/sessions"


def _svid(server_uri: str, client_uri: str = _SESSIONS_URI) -> peertls_config_pb2.ClientTLS:
    return peertls_config_pb2.ClientTLS(
        ca_file="/test/workload-ca",
        server_uri=server_uri,
        cert_file="/test/sessions-cert",
        key_file="/test/sessions-key",
        client_uri=client_uri,
    )


def _settings() -> config_pb2.Settings:
    return config_pb2.Settings(
        database_pool=DatabasePool(max_open=8, max_idle=4),
        wake_budget=config_pb2.WakeBudget(
            attempts_per_caller=10, window=Duration(seconds=60), deadline=Duration(seconds=600)
        ),
        background_migrations=background_testing.runner(),
        watch_lease=Duration(seconds=300),
        mailbox_notice_quiet=Duration(seconds=2),
        mailbox_notice_batchable_quiet=Duration(seconds=15),
        mailbox_notice_batchable_max_wait=Duration(seconds=30),
        mailbox_notice_max_wait=Duration(seconds=10),
        harness_host_request_timeout=Duration(seconds=10),
        watch_write_timeout=Duration(seconds=5),
        policy_namespace="test-policies",
        identity_claims="disabled",
        route_grant_check="disabled",
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target="test-policy-controller:8443", tls=_svid("spiffe://agentplane/policy-controller")
        ),
        gateway_tls=_svid("spiffe://agentplane/runtime-proxy"),
        rpc=listener_pb2.Listener(
            listen_address=":8080",
            tls=listener_pb2.TLS(cert_file="/test/workload-cert", key_file="/test/workload-key"),
            spiffe=listener_pb2.SpiffeAuth(ca_file="/test/workload-ca"),
        ),
    )


type Change = Callable[[config_pb2.Settings], None]


def _claims(claims: str, *, interval: int | None = None, timeout: int | None = None) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.identity_claims = claims
        if interval is not None:
            settings.identity_claim_sync_interval.CopyFrom(Duration(seconds=interval))
        if timeout is not None:
            settings.identity_claim_timeout.CopyFrom(Duration(seconds=timeout))

    return apply


def _gateway_svid(server_uri: str, client_uri: str = _SESSIONS_URI) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.gateway_tls.CopyFrom(_svid(server_uri, client_uri))

    return apply


def _gateway_without_caller_svid(settings: config_pb2.Settings) -> None:
    settings.gateway_tls.CopyFrom(
        peertls_config_pb2.ClientTLS(ca_file="/test/workload-ca", server_uri="spiffe://agentplane/runtime-proxy")
    )


def _central_sampler(tls: peertls_config_pb2.ClientTLS | None) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.central_sampler.CopyFrom(config_pb2.CentralSampler(target="test-sampler:8080", tls=tls))

    return apply


def _policy_service_caller(client_uri: str) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.policy_service.tls.client_uri = client_uri

    return apply


def _delegation() -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.dispatcher_service_delegation.CopyFrom(
            delegation_pb2.ServiceDelegation(
                actors=[delegation_pb2.ServiceDelegator(spiffe_id="spiffe://agentplane/actions")],
                methods=["/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput"],
            )
        )

    return apply


def _set(**fields: Any) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.MergeFrom(config_pb2.Settings(**fields))

    return apply


def _subscription_limits(**limits: int) -> Change:
    def apply(settings: config_pb2.Settings) -> None:
        settings.subscription_limits.CopyFrom(config_pb2.SubscriptionLimits(**limits))

    return apply


def _violations(change: Change) -> set[str]:
    settings = _settings()
    change(settings)
    return {violation.proto.rule_id for violation in protovalidate.collect_violations(settings)}


@pytest.mark.parametrize(
    "change",
    [
        pytest.param(lambda settings: None, id="Sessions SVID to the Gateway, claims disabled"),
        pytest.param(_claims("enabled", interval=60, timeout=60), id="claims with timeout at the interval"),
        pytest.param(_gateway_svid("spiffe://agentplane/runtime-proxy"), id="Sessions SVID to Runtime Gateway"),
        pytest.param(_central_sampler(_svid("spiffe://agentplane/central-sampler")), id="SVID sampler"),
        pytest.param(_delegation(), id="Action-provenance delegation"),
        pytest.param(lambda settings: settings.mailbox_notice_quiet.CopyFrom(Duration()), id="no notice quiet period"),
        pytest.param(_subscription_limits(active_per_session=1, sessions_per_identity=1), id="subscriptions"),
    ],
)
def test_valid_settings(change: Change) -> None:
    assert _violations(change) == set()


@pytest.mark.parametrize(
    ("change", "rule"),
    [
        pytest.param(_claims("maybe"), "string.in", id="unknown claims mode"),
        pytest.param(_claims("disabled", interval=60), "settings.identity_claims_disabled", id="disabled, interval"),
        pytest.param(_claims("disabled", timeout=10), "settings.identity_claims_disabled", id="disabled, timeout"),
        pytest.param(_claims("enabled", interval=60), "settings.identity_claims_enabled", id="enabled, no timeout"),
        pytest.param(
            _claims("enabled", interval=10, timeout=60), "settings.identity_claims_enabled", id="timeout past interval"
        ),
        pytest.param(_claims("enabled", interval=10, timeout=0), "duration.gte", id="zero timeout"),
        pytest.param(
            _gateway_svid("spiffe://agentplane/actions"), "settings.gateway_tls_server_uri", id="unrelated server"
        ),
        pytest.param(
            _gateway_svid("spiffe://agentplane/session-dispatcher"),
            "settings.gateway_tls_server_uri",
            id="the Dispatcher's own SVID",
        ),
        pytest.param(
            _gateway_svid("spiffe://agentplane/runtime-proxy", "spiffe://agentplane/app"),
            "settings.gateway_caller",
            id="Gateway SVID of another service",
        ),
        pytest.param(_gateway_without_caller_svid, "settings.gateway_caller", id="no Gateway caller SVID"),
        pytest.param(
            _central_sampler(_svid("spiffe://agentplane/policy-controller")),
            "central_sampler.server_uri",
            id="sampler with another server identity",
        ),
        pytest.param(
            _central_sampler(_svid("spiffe://agentplane/central-sampler", "spiffe://agentplane/app")),
            "central_sampler.caller",
            id="sampler SVID of another service",
        ),
        pytest.param(
            _central_sampler(
                peertls_config_pb2.ClientTLS(
                    ca_file="/test/workload-ca", server_uri="spiffe://agentplane/central-sampler"
                )
            ),
            "central_sampler.caller",
            id="no sampler caller SVID",
        ),
        pytest.param(_central_sampler(None), "required", id="no sampler TLS"),
        pytest.param(
            _policy_service_caller("spiffe://agentplane/session-dispatcher"),
            "settings.policy_service_caller",
            id="PolicyService caller of another service",
        ),
        pytest.param(
            _set(mailbox_notice_quiet=Duration(seconds=-1)), "duration.gte_lte", id="negative notice quiet period"
        ),
        pytest.param(
            lambda settings: settings.mailbox_notice_max_wait.CopyFrom(Duration()),
            "duration.gt_lte",
            id="no notice wait",
        ),
        pytest.param(_set(max_queued_per_session=0), "int32.gte", id="no queue"),
        pytest.param(_subscription_limits(active_per_session=2), "required", id="partial subscription limits"),
    ],
)
def test_invalid_settings(change: Change, rule: str) -> None:
    assert rule in _violations(change)


@pytest.mark.parametrize(
    "field",
    [
        "watch_lease",
        "mailbox_notice_quiet",
        "mailbox_notice_batchable_quiet",
        "mailbox_notice_batchable_max_wait",
        "mailbox_notice_max_wait",
        "harness_host_request_timeout",
        "watch_write_timeout",
    ],
)
def test_required_durations(field: str) -> None:
    assert "required" in _violations(lambda settings: settings.ClearField(field))


if __name__ == "__main__":
    pytest_bazel.main()
