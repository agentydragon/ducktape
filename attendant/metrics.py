"""One Prometheus registry per service. Only configured names become profile labels."""

from contextlib import suppress

import psutil
from prometheus_client import CollectorRegistry, Counter, Gauge, Histogram


class Metrics:
    def __init__(self) -> None:
        self.registry = CollectorRegistry()
        self.ready = Gauge(
            "attendant_connection_ready", "Verified connection", ["profile", "connection"], registry=self.registry
        )
        self.calls = Counter(
            "attendant_evaluations", "Evaluation attempts", ["profile", "connection", "outcome"], registry=self.registry
        )
        self.up = Gauge("attendant_browser_up", "Browser and display running", ["profile"], registry=self.registry)
        self.uptime = Gauge("attendant_browser_uptime_seconds", "Time since ready", ["profile"], registry=self.registry)
        self.tabs = Gauge("attendant_tabs", "Open pages in the persistent context", ["profile"], registry=self.registry)
        self.restarts = Counter("attendant_browser_restarts", "Relaunch attempts", ["profile"], registry=self.registry)
        self.startup = Histogram(
            "attendant_browser_startup_seconds",
            "Time until browser and display are available",
            ["profile"],
            registry=self.registry,
        )
        self.memory = Gauge(
            "attendant_browser_rss_bytes",
            "Sum of live Chromium process RSS, including shared memory in each process",
            ["profile"],
            registry=self.registry,
        )
        self.cpu = Counter(
            "attendant_browser_cpu_seconds",
            "Sampled Chromium process tree CPU time",
            ["profile"],
            registry=self.registry,
        )
        self.active = Gauge("attendant_cdp_connections", "Active tunnels", ["profile"], registry=self.registry)
        self.attempts = Counter(
            "attendant_cdp_attempts", "CDP upgrade requests", ["profile", "outcome"], registry=self.registry
        )
        self.traffic = Counter(
            "attendant_cdp_bytes", "Relayed CDP payload bytes", ["profile", "direction"], registry=self.registry
        )


class Usage:
    """Count CPU increments across renderer churn without subtracting exited processes."""

    def __init__(self, pid: int) -> None:
        self.root = psutil.Process(pid)
        self.previous: dict[psutil.Process, float] = {}

    def sample(self) -> tuple[int, float]:
        rss = 0
        cpu: dict[psutil.Process, float] = {}
        for process in [self.root, *self.root.children(recursive=True)]:
            with suppress(psutil.NoSuchProcess), process.oneshot():
                times = process.cpu_times()
                rss += process.memory_info().rss
                cpu[process] = times.user + times.system
        delta = sum(max(0, total - self.previous.get(process, 0)) for process, total in cpu.items())
        self.previous = cpu
        return rss, delta
