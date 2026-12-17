"""Exercise the DNS wire encoder and exporter metrics without a live cluster."""

import pytest
import pytest_bazel

from cluster.cdk8s.monitoring.dns_probe import DnsProbeError, Metrics, ProbeKey, encode_query, validate_response


def _response(query_id: int, flags: int = 0x8180, answer_count: int = 1) -> bytes:
    return (
        query_id.to_bytes(2, "big")
        + flags.to_bytes(2, "big")
        + b"\x00\x01"
        + answer_count.to_bytes(2, "big")
        + b"\x00\x00\x00\x00"
    )


def test_encode_query_has_expected_header_and_a_question() -> None:
    query = encode_query("kubernetes.default.svc.cluster.local", 0x1234)

    assert query[:12] == b"\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00"
    assert query.endswith(b"\x00\x00\x01\x00\x01")


@pytest.mark.parametrize(
    ("flags", "answer_count", "result"),
    [(0x8183, 0, "nxdomain"), (0x8182, 0, "servfail"), (0x8180, 0, "empty_answer"), (0x8380, 1, "truncated")],
)
def test_validate_response_classifies_dns_failures(flags: int, answer_count: int, result: str) -> None:
    with pytest.raises(DnsProbeError) as error:
        validate_response(_response(42, flags, answer_count), 42)

    assert error.value.result == result


def test_metrics_keep_counter_baselines_and_distinguish_failure_results() -> None:
    metrics = Metrics()
    key = ProbeKey("kube-dns", "vip", "udp", "kubernetes.default.svc.cluster.local", "10.96.0.10")
    metrics.prime_targets([key])
    metrics.record_probe(key, False, 2.0, "timeout")
    metrics.record_probe(key, False, 0.01, "nxdomain")

    rendered = metrics.render()
    assert (
        'dns_probe_attempts_total{server="kube-dns",server_type="vip",protocol="udp",name="kubernetes.default.svc.cluster.local"} 2'
        in rendered
    )
    assert (
        'dns_probe_failures_total{server="kube-dns",server_type="vip",protocol="udp",name="kubernetes.default.svc.cluster.local",result="timeout"} 1'
        in rendered
    )
    assert (
        'dns_probe_failures_total{server="kube-dns",server_type="vip",protocol="udp",name="kubernetes.default.svc.cluster.local",result="nxdomain"} 1'
        in rendered
    )


def test_metrics_remove_old_backend_addresses() -> None:
    metrics = Metrics()
    vip = ProbeKey("kube-dns", "vip", "udp", "kubernetes.default.svc.cluster.local", "10.96.0.10")
    backend = ProbeKey("10.244.0.2", "backend", "udp", "kubernetes.default.svc.cluster.local", "10.244.0.2")
    metrics.prime_targets([vip, backend])
    metrics.retain_targets("10.96.0.10", [])

    assert 'server="kube-dns"' in metrics.render()
    assert 'server="10.244.0.2"' not in metrics.render()


if __name__ == "__main__":
    pytest_bazel.main()
