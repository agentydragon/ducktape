"""config.proto's cross-field rules hold under protovalidate-py, which checks the settings cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration
from google.protobuf.message import Message

from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.notification_service import config_pb2

_CA = "/test/ca.pem"


def _svid(server_uri: str, client_uri: str = NOTIFICATIONS_URI) -> peertls_config_pb2.ClientTLS:
    return peertls_config_pb2.ClientTLS(
        ca_file=_CA,
        server_uri=server_uri,
        cert_file="/test/notifications.crt",
        key_file="/test/notifications.key",
        client_uri=client_uri,
    )


def _settings(**overrides: object) -> config_pb2.Settings:
    settings = config_pb2.Settings(
        namespace="test-agentplane",
        actions=config_pb2.Actions(url="https://actions.test", tls=_svid(ACTIONS_URI)),
        session_dispatcher=config_pb2.SessionDispatcher(
            target="dispatcher.test:8080", tls=_svid(SESSION_DISPATCHER_URI)
        ),
        rpc=listener_pb2.Listener(
            listen_address="0.0.0.0:8080",
            tls=listener_pb2.TLS(cert_file="/test/tls.crt", key_file="/test/tls.key"),
            auth=[listener_pb2.Auth(mode="spiffe", ca_file=_CA)],
        ),
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target="policy.test:8443", tls=_svid(POLICY_CONTROLLER_URI)
        ),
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
        pytest.param(_settings(), id="SVID peers"),
        pytest.param(_settings(database_max_idle=16), id="idle pool at the default open pool"),
        pytest.param(_settings(github=config_pb2.GitHub(fact_retention_hours=72)), id="default bodies within facts"),
        pytest.param(
            _settings(github=config_pb2.GitHub(retain_facts_indefinitely=True)), id="finite bodies, indefinite facts"
        ),
        pytest.param(
            _settings(
                github=config_pb2.GitHub(
                    retention={"facts": {"indefinite": {}}, "raw_bodies": {"duration": {"seconds": 0}}}
                )
            ),
            id="retention messages",
        ),
        pytest.param(
            _settings(
                github=config_pb2.GitHub(
                    app=config_pb2.GitHubApp(
                        app_id=1,
                        wake_policy=config_pb2.WAKE_MODE_TARGETED,
                        freshness=Duration(seconds=900),
                        pr_repair_interval=Duration(seconds=900),
                    )
                )
            ),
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
            _settings(actions=config_pb2.Actions(url="https://actions.test", tls=_svid(ACTIONS_URI, ACTIONS_URI))),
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
                    target="dispatcher.test:8080", tls=_svid(SANDBOX_CONTROLLER_URI)
                )
            ),
            "session_dispatcher.server_uri",
            id="another dispatcher server",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(app=config_pb2.GitHubApp(wake_policy=config_pb2.WAKE_MODE_SHADOW))),
            "required",
            id="App setting without app_id",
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
            _settings(
                github=config_pb2.GitHub(retention={"facts": {"indefinite": {}}}, retain_facts_indefinitely=True)
            ),
            "github.retention.one_form",
            id="both fact retention forms",
        ),
        pytest.param(
            _settings(github=config_pb2.GitHub(retention={"raw_bodies": {"indefinite": {}}})),
            "github.raw_bodies_within_facts",
            id="indefinite body message, finite facts",
        ),
        pytest.param(
            _settings(
                github=config_pb2.GitHub(app=config_pb2.GitHubApp(app_id=1, pr_repair_interval=Duration(seconds=599)))
            ),
            "github_app.pr_repair_interval",
            id="repair before the default freshness",
        ),
        pytest.param(
            _settings(
                github=config_pb2.GitHub(app=config_pb2.GitHubApp(app_id=1, webhook_queue_wait=Duration(seconds=10)))
            ),
            "github_app.webhook_deadlines",
            id="queue wait at the default timeout",
        ),
        pytest.param(
            _settings(
                policy_service=peertls_config_pb2.PolicyServicePeer(
                    target="policy.test:8443", tls=_svid(POLICY_CONTROLLER_URI, ACTIONS_URI)
                )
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
