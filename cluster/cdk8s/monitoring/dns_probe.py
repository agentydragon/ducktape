"""Small standard-library DNS probe exporter, copied into the probe DaemonSet ConfigMap.

It probes every configured A record over UDP and TCP against the kube-dns Service VIP and
each ready address in the named kube-system/kube-dns Endpoints object. The script has no
third-party runtime dependencies; Kubernetes API access uses the pod's projected token and
the cluster CA.
"""

from __future__ import annotations

import concurrent.futures
import http.server
import ipaddress
import json
import os
import secrets
import socket
import ssl
import threading
import time
import urllib.request
from collections.abc import Iterable
from pathlib import Path
from typing import NamedTuple, cast

_API_VERSION_PATH = "/api/v1/namespaces/kube-system"
_SERVICE_ACCOUNT_DIR = Path("/var/run/secrets/kubernetes.io/serviceaccount")
_TOKEN_PATH = _SERVICE_ACCOUNT_DIR / "token"
_CA_PATH = _SERVICE_ACCOUNT_DIR / "ca.crt"
_NAMES_PATH = Path("/etc/dns-probe/names.json")
_METRICS_PORT = 9407
_PROBE_INTERVAL_SECONDS = 10
_DISCOVERY_INTERVAL_SECONDS = 30
_PROBE_TIMEOUT_SECONDS = 2
_PROBE_WORKERS = 16
_UDP = "udp"
_TCP = "tcp"
_DNS_PORT = 53
_FAILURE_REASONS = (
    "timeout",
    "transport_error",
    "nxdomain",
    "servfail",
    "rcode_error",
    "empty_answer",
    "truncated",
    "invalid_response",
    "invalid_target",
)


class ProbeKey(NamedTuple):
    server: str
    server_type: str
    protocol: str
    name: str
    address: str


class DnsProbeError(ValueError):
    """The DNS server returned a response that did not resolve the requested name."""

    def __init__(self, result: str, message: str) -> None:
        super().__init__(message)
        self.result = result


def encode_query(name: str, query_id: int) -> bytes:
    """Build one recursive IN/A query with the supplied transaction id."""
    labels = name.rstrip(".").split(".")
    if not labels or any(not label for label in labels):
        raise ValueError(f"invalid DNS name: {name!r}")
    encoded_labels = [label.encode("idna") for label in labels]
    if any(not label or len(label) > 63 for label in encoded_labels):
        raise ValueError(f"invalid DNS label in name: {name!r}")
    encoded_name = b"".join(bytes((len(label),)) + label for label in encoded_labels)
    if len(encoded_name) + 1 > 255:
        raise ValueError(f"DNS name is too long: {name!r}")
    # RD=1, one question, no answers/authority/additional records, A/IN.
    return (
        query_id.to_bytes(2, "big")
        + b"\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00"
        + encoded_name
        + b"\x00\x00\x01\x00\x01"
    )


def validate_response(response: bytes, query_id: int) -> None:
    """Reject mismatched, truncated, errored, or empty answers."""
    if len(response) < 12:
        raise DnsProbeError("invalid_response", "short DNS response")
    response_id = int.from_bytes(response[:2], "big")
    flags = int.from_bytes(response[2:4], "big")
    answer_count = int.from_bytes(response[6:8], "big")
    if response_id != query_id:
        raise DnsProbeError("invalid_response", "DNS transaction id mismatch")
    if not flags & 0x8000:
        raise DnsProbeError("invalid_response", "DNS response flag is missing")
    if flags & 0x0200:
        raise DnsProbeError("truncated", "truncated DNS response")
    response_code = flags & 0x000F
    if response_code == 3:
        raise DnsProbeError("nxdomain", "DNS name does not exist")
    if response_code == 2:
        raise DnsProbeError("servfail", "DNS server returned SERVFAIL")
    if response_code:
        raise DnsProbeError("rcode_error", f"DNS response code {response_code}")
    if answer_count == 0:
        raise DnsProbeError("empty_answer", "empty DNS answer")


def _read_exact(connection: socket.socket, size: int) -> bytes:
    parts = bytearray()
    while len(parts) < size:
        chunk = connection.recv(size - len(parts))
        if not chunk:
            raise DnsProbeError("invalid_response", "connection closed before the DNS response was complete")
        parts.extend(chunk)
    return bytes(parts)


def probe_dns(server: str, protocol: str, name: str, *, timeout: float = _PROBE_TIMEOUT_SECONDS) -> float:
    """Return elapsed seconds for one successful UDP or TCP DNS lookup."""
    if protocol not in (_UDP, _TCP):
        raise ValueError(f"unsupported DNS protocol: {protocol!r}")
    query_id = secrets.randbits(16)
    query = encode_query(name, query_id)
    address = ipaddress.ip_address(server)
    family = socket.AF_INET if address.version == 4 else socket.AF_INET6
    started = time.monotonic()

    if protocol == _UDP:
        with socket.socket(family, socket.SOCK_DGRAM) as connection:
            connection.settimeout(timeout)
            connection.connect((server, _DNS_PORT))
            connection.sendall(query)
            response = connection.recv(65535)
    else:
        with socket.create_connection((server, _DNS_PORT), timeout=timeout) as connection:
            connection.settimeout(timeout)
            connection.sendall(len(query).to_bytes(2, "big") + query)
            response_length = int.from_bytes(_read_exact(connection, 2), "big")
            response = _read_exact(connection, response_length)

    validate_response(response, query_id)
    return time.monotonic() - started


class Metrics:
    """Thread-safe, bounded in-memory metrics for the current process lifetime."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._attempts: dict[ProbeKey, int] = {}
        self._failures: dict[tuple[ProbeKey, str], int] = {}
        self._success: dict[ProbeKey, int] = {}
        self._duration: dict[ProbeKey, float] = {}
        self._discovery_success = 0
        self._discovery_failures = 0
        self._backend_count = 0

    def prime_targets(self, keys: Iterable[ProbeKey]) -> None:
        """Publish zero counter baselines before the first result for each active target."""
        with self._lock:
            for key in keys:
                self._attempts.setdefault(key, 0)
                for result in _FAILURE_REASONS:
                    self._failures.setdefault((key, result), 0)

    def retain_targets(self, service_ip: str, backend_ips: Iterable[str]) -> None:
        """Drop obsolete addresses so removed backend series become stale at the next scrape."""
        active = {(service_ip, "vip"), *((address, "backend") for address in backend_ips)}
        with self._lock:
            for values in (self._attempts, self._success, self._duration):
                for key in list(values):
                    if (key.address, key.server_type) not in active:
                        del values[key]
            for failure_key in list(self._failures):
                probe_key, _result = failure_key
                if (probe_key.address, probe_key.server_type) not in active:
                    del self._failures[failure_key]

    def record_probe(self, key: ProbeKey, success: bool, duration: float, result: str | None) -> None:
        with self._lock:
            self._attempts[key] = self._attempts.get(key, 0) + 1
            if not success:
                failure_key = (key, result or "invalid_response")
                self._failures[failure_key] = self._failures.get(failure_key, 0) + 1
            self._success[key] = int(success)
            self._duration[key] = duration

    def record_discovery(self, success: bool, backend_count: int) -> None:
        with self._lock:
            self._discovery_success = int(success)
            self._backend_count = backend_count
            if not success:
                self._discovery_failures += 1

    @staticmethod
    def _escape_label(value: str) -> str:
        return value.replace("\\", "\\\\").replace("\n", "\\n").replace('"', '\\"')

    @classmethod
    def _sample(cls, name: str, labels: tuple[tuple[str, str], ...], value: int | float) -> str:
        label_text = ",".join(f'{label}="{cls._escape_label(label_value)}"' for label, label_value in labels)
        return f"{name}{{{label_text}}} {value}"

    @staticmethod
    def _probe_labels(key: ProbeKey) -> tuple[tuple[str, str], ...]:
        return (
            ("server", key.server),
            ("server_type", key.server_type),
            ("protocol", key.protocol),
            ("name", key.name),
        )

    def render(self) -> str:
        with self._lock:
            attempts = sorted(self._attempts.items())
            failures = sorted(self._failures.items())
            successes = sorted(self._success.items())
            durations = sorted(self._duration.items())
            discovery_success = self._discovery_success
            discovery_failures = self._discovery_failures
            backend_count = self._backend_count

        lines = [
            "# HELP dns_probe_attempts_total DNS queries attempted since exporter start.",
            "# TYPE dns_probe_attempts_total counter",
            *(self._sample("dns_probe_attempts_total", self._probe_labels(key), value) for key, value in attempts),
            "# HELP dns_probe_failures_total DNS queries that failed since exporter start.",
            "# TYPE dns_probe_failures_total counter",
            *(
                self._sample("dns_probe_failures_total", (*self._probe_labels(key), ("result", result)), value)
                for (key, result), value in failures
            ),
            "# HELP dns_probe_success Whether the most recent DNS query succeeded.",
            "# TYPE dns_probe_success gauge",
            *(self._sample("dns_probe_success", self._probe_labels(key), value) for key, value in successes),
            "# HELP dns_probe_duration_seconds Duration of the most recent DNS query.",
            "# TYPE dns_probe_duration_seconds gauge",
            *(self._sample("dns_probe_duration_seconds", self._probe_labels(key), value) for key, value in durations),
            "# HELP dns_probe_discovery_success Whether the most recent Kubernetes target refresh succeeded.",
            "# TYPE dns_probe_discovery_success gauge",
            f"dns_probe_discovery_success {discovery_success}",
            "# HELP dns_probe_discovery_failures_total Kubernetes target refresh failures since exporter start.",
            "# TYPE dns_probe_discovery_failures_total counter",
            f"dns_probe_discovery_failures_total {discovery_failures}",
            "# HELP dns_probe_backend_count Number of ready CoreDNS backend IPs currently discovered.",
            "# TYPE dns_probe_backend_count gauge",
            f"dns_probe_backend_count {backend_count}",
        ]
        return "\n".join(lines) + "\n"


class MetricsHandler(http.server.BaseHTTPRequestHandler):
    metrics: Metrics

    def do_GET(self) -> None:
        if self.path == "/healthz":
            body = b"ok\n"
            content_type = "text/plain; charset=utf-8"
        elif self.path == "/metrics":
            body = self.metrics.render().encode()
            content_type = "text/plain; version=0.0.4; charset=utf-8"
        else:
            body = b"not found\n"
            content_type = "text/plain; charset=utf-8"
            self.send_response(404)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, _format: str, *_args: object) -> None:
        return


class MetricsServer(http.server.ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True


def _api_json(path: str) -> dict[str, object]:
    host = os.environ["KUBERNETES_SERVICE_HOST"]
    port = os.environ.get("KUBERNETES_SERVICE_PORT_HTTPS", os.environ.get("KUBERNETES_SERVICE_PORT", "443"))
    authority = f"[{host}]" if ":" in host else host
    request = urllib.request.Request(
        f"https://{authority}:{port}{path}",
        headers={"Authorization": f"Bearer {_TOKEN_PATH.read_text().strip()}", "Accept": "application/json"},
    )
    context = ssl.create_default_context(cafile=str(_CA_PATH))
    with urllib.request.urlopen(request, timeout=_PROBE_TIMEOUT_SECONDS, context=context) as response:
        return cast(dict[str, object], json.load(response))


def discover_targets() -> tuple[str, list[str]]:
    """Read only the named kube-dns Service and Endpoints objects in kube-system."""
    service = _api_json(f"{_API_VERSION_PATH}/services/kube-dns")
    endpoints = _api_json(f"{_API_VERSION_PATH}/endpoints/kube-dns")
    spec = service.get("spec")
    service_ip = spec.get("clusterIP") if isinstance(spec, dict) else None
    if not isinstance(service_ip, str) or service_ip == "None":
        raise ValueError("kube-system/kube-dns has no ClusterIP")
    ipaddress.ip_address(service_ip)

    address_list: set[str] = set()
    subsets = endpoints.get("subsets")
    if isinstance(subsets, list):
        for subset in subsets:
            if not isinstance(subset, dict):
                continue
            addresses = subset.get("addresses")
            if not isinstance(addresses, list):
                continue
            for endpoint in addresses:
                if not isinstance(endpoint, dict) or not isinstance(endpoint.get("ip"), str):
                    continue
                address = endpoint["ip"]
                ipaddress.ip_address(address)
                address_list.add(address)
    return service_ip, sorted(address_list)


def _targets(service_ip: str | None, backend_ips: Iterable[str]) -> list[tuple[str, str, str]]:
    targets = [("kube-dns", service_ip, "vip")] if service_ip is not None else []
    targets.extend((address, address, "backend") for address in sorted(set(backend_ips)))
    return [(server, address, server_type) for server, address, server_type in targets if address is not None]


def _run_probe(key: ProbeKey) -> tuple[bool, float, str | None]:
    started = time.monotonic()
    try:
        duration = probe_dns(key.address, key.protocol, key.name)
        return True, duration, None
    except DnsProbeError as error:
        return False, time.monotonic() - started, error.result
    except TimeoutError:
        return False, time.monotonic() - started, "timeout"
    except OSError:
        return False, time.monotonic() - started, "transport_error"
    except ValueError:
        return False, time.monotonic() - started, "invalid_target"


def _load_names() -> list[str]:
    names = json.loads(_NAMES_PATH.read_text())
    if not isinstance(names, list) or not names or any(not isinstance(name, str) for name in names):
        raise ValueError("DNS query names must be a nonempty JSON array of strings")
    return names


def main() -> None:
    names = _load_names()
    metrics = Metrics()
    service_ip: str | None = None
    backend_ips: list[str] = []
    try:
        service_ip, backend_ips = discover_targets()
        metrics.record_discovery(True, len(backend_ips))
    except OSError, ValueError, KeyError, ssl.SSLError:
        metrics.record_discovery(False, 0)
    metrics.prime_targets(
        ProbeKey(server, server_type, protocol, name, address)
        for server, address, server_type in _targets(service_ip, backend_ips)
        for protocol in (_UDP, _TCP)
        for name in names
    )
    handler = type("Handler", (MetricsHandler,), {"metrics": metrics})
    server = MetricsServer(("0.0.0.0", _METRICS_PORT), handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    # Let the first scrape observe zero-valued counter baselines before probes begin.
    time.sleep(_PROBE_INTERVAL_SECONDS)
    next_discovery = time.monotonic() + _DISCOVERY_INTERVAL_SECONDS
    with concurrent.futures.ThreadPoolExecutor(max_workers=_PROBE_WORKERS) as workers:
        while True:
            cycle_started = time.monotonic()
            if cycle_started >= next_discovery:
                try:
                    service_ip, backend_ips = discover_targets()
                    metrics.record_discovery(True, len(backend_ips))
                    metrics.retain_targets(service_ip, backend_ips)
                except OSError, ValueError, KeyError, ssl.SSLError:
                    metrics.record_discovery(False, len(backend_ips))
                next_discovery = cycle_started + _DISCOVERY_INTERVAL_SECONDS

            probes = [
                ProbeKey(server, server_type, protocol, name, address)
                for server, address, server_type in _targets(service_ip, backend_ips)
                for protocol in (_UDP, _TCP)
                for name in names
            ]
            metrics.prime_targets(probes)
            futures = {workers.submit(_run_probe, key): key for key in probes}
            for future in concurrent.futures.as_completed(futures):
                metrics.record_probe(futures[future], *future.result())
            time.sleep(max(0.0, _PROBE_INTERVAL_SECONDS - (time.monotonic() - cycle_started)))


if __name__ == "__main__":
    main()
