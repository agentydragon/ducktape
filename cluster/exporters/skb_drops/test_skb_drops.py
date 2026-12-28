"""Load the program into the test machine's kernel and count a real drop."""

import socket
from urllib.request import urlopen

import pytest_bazel
from prometheus_client.parser import text_string_to_metric_families
from testcontainers.core.wait_strategies import HttpWaitStrategy

from cluster.exporters.skb_drops import image_layout
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer

_PORT = 9435
_PACKETS = 50


def _drops(url: str, *, device: str, reason: str) -> float:
    with urlopen(f"{url}/metrics", timeout=5) as response:
        families = text_string_to_metric_families(response.read().decode())
    return sum(
        sample.value
        for family in families
        for sample in family.samples
        if sample.name == "ebpf_exporter_skb_drops_total" and sample.labels == {"device": device, "reason": reason}
    )


def test_counts_datagrams_without_a_socket() -> None:
    with (
        LoggedContainer(load_oci_image(image_layout.LAYOUT_RLOCATION), test_name="skb-drops")
        .with_kwargs(cap_drop=["ALL"], cap_add=["BPF", "PERFMON"], read_only=True)
        .with_exposed_ports(_PORT) as exporter
    ):
        HttpWaitStrategy(_PORT, "/metrics").with_startup_timeout(30).wait_until_ready(exporter)
        url = f"http://{exporter.get_container_host_ip()}:{exporter.get_exposed_port(_PORT)}"
        before = _drops(url, device="lo", reason="NO_SOCKET")
        with (
            socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sender,
            socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as closed,
        ):
            closed.bind(("127.0.0.1", 0))
            target = closed.getsockname()
            closed.close()
            # Unconnected, so the ICMP error for one datagram does not fail the next send.
            for _ in range(_PACKETS):
                sender.sendto(b"x", target)
        assert _drops(url, device="lo", reason="NO_SOCKET") - before >= _PACKETS


if __name__ == "__main__":
    pytest_bazel.main()
