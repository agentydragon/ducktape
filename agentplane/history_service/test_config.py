"""config.proto's rules hold under protovalidate-py, which checks what cdk8s renders."""

from collections.abc import Callable

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration

from agentplane.history_service import config_pb2
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2
from agentplane.postgres.background import runner_pb2
from agentplane.proto.database_pool_pb2 import DatabasePool


def _settings() -> config_pb2.Settings:
    return config_pb2.Settings(
        read_database_pool=DatabasePool(max_open=6, max_idle=3),
        fold_database_pool=DatabasePool(max_open=4, max_idle=2),
        ingress_database_pool=DatabasePool(max_open=12, max_idle=6),
        rpc=listener_pb2.Listener(
            listen_address="0.0.0.0:8080",
            tls=listener_pb2.TLS(cert_file="/test/history.crt", key_file="/test/history.key"),
            spiffe=listener_pb2.SpiffeAuth(ca_file="/test/workload-ca.crt"),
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
        background_migrations=runner_pb2.Runner(
            lease=Duration(seconds=60),
            lock_timeout=Duration(seconds=1),
            batch_delay=Duration(),
            pass_delay=Duration(),
            poll=Duration(seconds=1),
            max_retained_wal_bytes=1 << 30,
            status_interval=Duration(seconds=1),
        ),
        follow_limits=config_pb2.FollowLimits(entries=128, settlements=128, max_bytes=1 << 20),
        request_timeout=Duration(seconds=15),
        migration_timeout=Duration(seconds=600),
        fold_interval=Duration(seconds=2),
        watch_lease=Duration(seconds=300),
    )


def _set_sampler(settings: config_pb2.Settings) -> None:
    settings.ingress.sampler_service_actor = "spiffe://agentplane/central-sampler"
    settings.ingress.allow_sampler_protection = True


@pytest.mark.parametrize(
    "change",
    [pytest.param(lambda settings: None, id="required only"), pytest.param(_set_sampler, id="protection with sampler")],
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
    settings.service_caller_methods.callers["spiffe://agentplane/agents/test-worker"].methods.append(
        "/agentplane.history_service.HistoryService/GetSessionSummary"
    )


def _listener_without_spiffe(settings: config_pb2.Settings) -> None:
    settings.rpc.ClearField("spiffe")


def _lock_timeout_outlasting_lease(settings: config_pb2.Settings) -> None:
    settings.background_migrations.lock_timeout.seconds = 60


@pytest.mark.parametrize(
    "change",
    [
        pytest.param(_protection_without_sampler, id="protection without sampler"),
        pytest.param(_policy_service_as_app, id="policy service as another caller"),
        pytest.param(_agent_reader, id="agent identity as reader service"),
        pytest.param(_listener_without_spiffe, id="listener without spiffe"),
        pytest.param(_lock_timeout_outlasting_lease, id="lock timeout outlasting lease"),
    ],
)
def test_invalid_settings(change: Callable[[config_pb2.Settings], None]) -> None:
    settings = _settings()
    change(settings)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


@pytest.mark.parametrize(
    "field", ["follow_limits", "request_timeout", "migration_timeout", "fold_interval", "watch_lease"]
)
def test_required_settings(field: str) -> None:
    settings = _settings()
    settings.ClearField(field)
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(settings)


if __name__ == "__main__":
    pytest_bazel.main()
