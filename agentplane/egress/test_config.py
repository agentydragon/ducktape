"""config.proto's rules hold under protovalidate-py, which checks the settings cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration

from agentplane.egress.config_pb2 import DecisionWatchQueues, GitHubAPI, Postgres, Settings, UpstreamPools
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import EGRESS_PROXY_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI
from agentplane.proto.database_pool_pb2 import DatabasePool


def _settings(client_uri: str = EGRESS_PROXY_URI) -> Settings:
    return Settings(
        database_operation_timeout=Duration(seconds=2),
        pgcancel_worker_limit=32,
        database_pool=DatabasePool(max_open=2, max_idle=2),
        decision_watch_queues=DecisionWatchQueues(listener=2048, subscriber=16, window_subscriber=16),
        rules_namespace="test-rules",
        credentials_namespace="test-credentials",
        allowed_service_account_namespaces=["test-environments"],
        forward=listener_pb2.Listener(
            listen_address="127.0.0.1:8888",
            tls=listener_pb2.TLS(cert_file="/svid/tls.crt", key_file="/svid/tls.key"),
            spiffe=listener_pb2.SpiffeAuth(ca_file="/svid/ca.crt"),
        ),
        upstream_pools=UpstreamPools(
            max_cached_upstreams=256,
            max_idle_per_upstream=4,
            idle_timeout=Duration(seconds=90),
            tls_handshake_timeout=Duration(seconds=10),
        ),
        idle_timeout=Duration(seconds=120),
        read_header_timeout=Duration(seconds=30),
        stale_policy_cutoff=Duration(seconds=40),
        decision_history_size=200,
        decision_retention=Duration(seconds=7 * 24 * 3600),
        decision_queue_size=2000,
        decision_batch_size=100,
        watch_write_timeout=Duration(seconds=5),
        ca_cert="/ca.crt",
        ca_key="/ca.key",
        policy_service=config_pb2.PolicyServicePeer(
            target="policy-controller.test:8443",
            tls=config_pb2.ClientTLS(
                ca_file="/svid/ca.crt",
                server_uri=POLICY_CONTROLLER_URI,
                cert_file="/svid/tls.crt",
                key_file="/svid/tls.key",
                client_uri=client_uri,
            ),
        ),
    )


def _postgres(*, capacity: int, workers: int) -> Postgres:
    return Postgres(
        cancel_capacity=capacity,
        cancel_workers=workers,
        cancel_timeout=Duration(seconds=5),
        setup_timeout=Duration(seconds=5),
        drain_grace=Duration(seconds=3),
    )


def _rule_ids(settings: Settings) -> set[str]:
    return {violation.proto.rule_id for violation in protovalidate.collect_violations(settings)}


def test_minimal_settings_are_valid() -> None:
    assert _rule_ids(_settings()) == set()


@pytest.mark.parametrize("field", ["ca_cert", "ca_key"])
def test_interception_ca_files_are_absolute_paths(field: str) -> None:
    settings = _settings()
    setattr(settings, field, "ca/tls.pem")
    assert _rule_ids(settings) == {"string.prefix"}


def test_policy_service_caller_is_the_proxy() -> None:
    assert _rule_ids(_settings(client_uri=MCP_EDGE_URI)) == {"settings.policy_service_caller"}


@pytest.mark.parametrize(
    ("field", "zero"),
    [
        ("idle_timeout", Settings(idle_timeout=Duration())),
        ("read_header_timeout", Settings(read_header_timeout=Duration())),
        ("stale_policy_cutoff", Settings(stale_policy_cutoff=Duration())),
    ],
)
def test_proxy_timeouts_are_required_and_positive(field: str, zero: Settings) -> None:
    settings = _settings()
    settings.ClearField(field)
    assert _rule_ids(settings) == {"required"}
    settings.MergeFrom(zero)
    assert _rule_ids(settings) == {"duration.gt"}


def test_github_api_requires_lookup_parallelism() -> None:
    settings = _settings()
    settings.github_api.SetInParent()
    assert _rule_ids(settings) == {"required"}
    settings.github_api.CopyFrom(GitHubAPI(stack_pr_lookup_parallelism=4))
    assert _rule_ids(settings) == set()


def test_postgres_cancel_workers_fit_capacity() -> None:
    settings = _settings()
    settings.postgres.CopyFrom(_postgres(capacity=4, workers=4))
    assert _rule_ids(settings) == set()
    settings.postgres.CopyFrom(_postgres(capacity=2, workers=3))
    assert _rule_ids(settings) == {"postgres.cancel_workers"}


@pytest.mark.parametrize(("network", "valid"), [("127.0.0.0/8", True), ("::1/128", True), ("127.0.0.1/8", False)])
def test_exempt_networks_are_network_prefixes(network: str, valid: bool) -> None:
    settings = _settings()
    settings.exempt_networks.append(network)
    assert (_rule_ids(settings) == set()) == valid


if __name__ == "__main__":
    pytest_bazel.main()
