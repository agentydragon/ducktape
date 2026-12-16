"""config.proto's cross-field rules hold under protovalidate-py, which checks the settings cdk8s renders."""

from pathlib import Path

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.message import Message

from agentplane.identity.auth.listener import TLS, Listener, SPIFFEAuth
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
    PolicyServicePeer,
)
from agentplane.notification_service import config_pb2

_CA = Path("/test/ca.pem")


def _svid(server_uri: str, client_uri: str = NOTIFICATIONS_URI) -> ClientTLS:
    return ClientTLS(
        ca_file=_CA,
        server_uri=server_uri,
        cert_file=Path("/test/notifications.crt"),
        key_file=Path("/test/notifications.key"),
        client_uri=client_uri,
    )


def _settings(**overrides: object) -> config_pb2.Settings:
    settings = config_pb2.Settings(
        namespace="test-agentplane",
        actions=config_pb2.Actions(url="http://actions.test", token_file="/test/tokens/actions"),
        session_dispatcher=config_pb2.SessionDispatcher(
            target="dispatcher.test:8080", token_file="/test/tokens/dispatcher"
        ),
        rpc=Listener(
            listen_address="0.0.0.0:8080",
            tls=TLS(cert_file=Path("/test/tls.crt"), key_file=Path("/test/tls.key")),
            auth=[SPIFFEAuth(ca_file=_CA)],
        ).config(),
        policy_service=PolicyServicePeer(target="policy.test:8443", tls=_svid(POLICY_CONTROLLER_URI)).config(),
    )
    for name, value in overrides.items():
        if isinstance(value, Message):
            getattr(settings, name).CopyFrom(value)
        else:
            setattr(settings, name, value)
    return settings


def _violations(settings: config_pb2.Settings) -> set[str]:
    return {violation.proto.rule_id for violation in protovalidate.collect_violations(settings)}


@pytest.mark.parametrize(
    "settings",
    [
        pytest.param(_settings(), id="bearer peers"),
        pytest.param(
            _settings(
                actions=config_pb2.Actions(url="https://actions.test", tls=_svid(ACTIONS_URI).config()),
                session_dispatcher=config_pb2.SessionDispatcher(
                    target="dispatcher.test:8080", tls=_svid(SESSION_DISPATCHER_URI).config()
                ),
            ),
            id="SVID peers",
        ),
        pytest.param(_settings(database_max_idle=16), id="idle pool at the default open pool"),
        pytest.param(_settings(github=config_pb2.GitHub(fact_retention_hours=72)), id="default bodies within facts"),
        pytest.param(
            _settings(github=config_pb2.GitHub(retain_facts_indefinitely=True)), id="finite bodies, indefinite facts"
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(app_id=1, freshness_seconds=900, pr_repair_interval_seconds=900)),
            id="repair at freshness",
        ),
    ],
)
def test_valid_settings(settings: config_pb2.Settings) -> None:
    assert _violations(settings) == set()


@pytest.mark.parametrize(
    ("settings", "rule"),
    [
        pytest.param(_settings(database_max_idle=17), "settings.database_pool", id="idle pool above the default"),
        pytest.param(
            _settings(
                actions=config_pb2.Actions(
                    url="https://actions.test", tls=_svid(ACTIONS_URI).config(), token_file="/test/tokens/actions"
                )
            ),
            "actions.caller",
            id="SVID with bearer fallback",
        ),
        pytest.param(
            _settings(
                actions=config_pb2.Actions(url="https://actions.test", tls=_svid(ACTIONS_URI, ACTIONS_URI).config())
            ),
            "actions.caller",
            id="another caller SVID",
        ),
        pytest.param(
            _settings(actions=config_pb2.Actions(url="https://actions.test")),
            "actions.caller",
            id="no caller credential",
        ),
        pytest.param(
            _settings(
                session_dispatcher=config_pb2.SessionDispatcher(
                    target="dispatcher.test:8080", tls=_svid(SANDBOX_CONTROLLER_URI).config()
                )
            ),
            "session_dispatcher.server_uri",
            id="another dispatcher server",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(wake_mode="shadow")), "github.app_id", id="App setting without app_id"
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(fact_retention_hours=71)),
            "github.raw_bodies_within_facts",
            id="default bodies beyond facts",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(retain_raw_bodies_indefinitely=True)),
            "github.raw_bodies_within_facts",
            id="indefinite bodies, finite facts",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(retain_facts_indefinitely=True, fact_retention_hours=7)),
            "github.fact_retention",
            id="indefinite facts with hours",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(app_id=1, pr_repair_interval_seconds=599)),
            "github.pr_repair_interval",
            id="repair before the default freshness",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(app_id=1, webhook_queue_wait_ms=10000)),
            "github.webhook_deadlines",
            id="queue wait at the default timeout",
        ),
        pytest.param(
            _settings(
                policy_service=PolicyServicePeer(
                    target="policy.test:8443", tls=_svid(POLICY_CONTROLLER_URI, ACTIONS_URI)
                ).config()
            ),
            "settings.policy_service_caller",
            id="another PolicyService caller",
        ),
    ],
)
def test_invalid_settings(settings: config_pb2.Settings, rule: str) -> None:
    assert rule in _violations(settings)


if __name__ == "__main__":
    pytest_bazel.main()
