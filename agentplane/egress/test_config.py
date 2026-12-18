"""config.proto's rules hold under protovalidate-py, which checks the settings cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.duration_pb2 import Duration

from agentplane.egress.config_pb2 import FeatureGates, GitHubAPI, Postgres, Settings
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import EGRESS_PROXY_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI


def _settings(client_uri: str = EGRESS_PROXY_URI) -> Settings:
    return Settings(
        rules_namespace="test-rules",
        credentials_namespace="test-credentials",
        allowed_service_account_namespaces=["test-sandboxes"],
        forward=listener_pb2.Listener(
            listen_address="127.0.0.1:8888",
            tls=listener_pb2.TLS(cert_file="/svid/tls.crt", key_file="/svid/tls.key"),
            auth=[listener_pb2.Auth(mode="spiffe", ca_file="/svid/ca.crt")],
        ),
        idle_timeout=Duration(seconds=120),
        read_header_timeout=Duration(seconds=30),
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


def test_policy_service_caller_is_the_proxy() -> None:
    assert _rule_ids(_settings(client_uri=MCP_EDGE_URI)) == {"settings.policy_service_caller"}


@pytest.mark.parametrize(
    ("field", "zero"),
    [
        ("idle_timeout", Settings(idle_timeout=Duration())),
        ("read_header_timeout", Settings(read_header_timeout=Duration())),
    ],
)
def test_proxy_timeouts_are_required_and_positive(field: str, zero: Settings) -> None:
    settings = _settings()
    settings.ClearField(field)
    assert _rule_ids(settings) == {f"settings.{field}_required"}
    settings.MergeFrom(zero)
    assert _rule_ids(settings) == {"duration.gt"}


def test_github_api_gate_requires_lookup_parallelism() -> None:
    settings = _settings()
    settings.feature_gates.CopyFrom(FeatureGates(github_api=True))
    assert _rule_ids(settings) == {"settings.github_api_parallelism"}
    settings.github_stack_pr_lookup_parallelism = 4
    assert _rule_ids(settings) == set()


def test_github_api_replaces_the_legacy_gate_fields() -> None:
    settings = _settings()
    settings.github_api.CopyFrom(GitHubAPI(stack_pr_lookup_parallelism=4))
    assert _rule_ids(settings) == set()
    settings.github_stack_pr_lookup_parallelism = 4
    assert _rule_ids(settings) == {"settings.github_api_once"}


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


@pytest.mark.parametrize(
    ("logger", "level", "valid"), [("root", "DEBUG", True), ("root", "TRACE", False), ("agentplane", "INFO", False)]
)
def test_log_levels_name_only_root(logger: str, level: str, valid: bool) -> None:
    settings = _settings()
    settings.log_levels[logger] = level
    assert (_rule_ids(settings) == set()) == valid


if __name__ == "__main__":
    pytest_bazel.main()
