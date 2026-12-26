"""Go runtime and process health of the Agentplane services, one series per service."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

# Services export these over OTLP (`agentplane/observability`); the job is `agentplane/<service>`.
_OTLP = 'job=~"agentplane/.+"'
# Services whose `/metrics` a ServiceMonitor scrapes expose the standard Prometheus Go and process collectors.
_SCRAPED = 'namespace="agentplane-staging",job=~"environments|mcp-edge|policy-controller"'
_CONTAINERS = (
    'namespace="agentplane-staging",pod!="",'
    'container=~"central-sampler|actions|history-service|ingress|app|github-observer|sessions|environments|mcp-edge|proxy|policy-controller"'
)


def _service(expr: str, *, source: str, pattern: str) -> str:
    return f'label_replace({expr}, "service", "$1", "{source}", "{pattern}")'


def _by_service(otlp: str, scraped: str, *, aggregate: str = "max") -> str:
    """One series per service from the OTLP and the Prometheus-scraped instruments alike."""
    otlp_series = _service(otlp.format(selector=_OTLP), source="job", pattern="agentplane/(.+)")
    scraped_series = _service(scraped.format(selector=_SCRAPED), source="job", pattern="(.+)")
    return f"{aggregate} by (service) ({otlp_series} or {scraped_series})"


_RSS = _by_service("process_memory_rss{{{selector}}}", "process_resident_memory_bytes{{{selector}}}")
_HEAP = _by_service("runtime_go_mem_heap_inuse{{{selector}}}", "go_memstats_heap_inuse_bytes{{{selector}}}")
_GOROUTINES = _by_service("runtime_go_goroutines{{{selector}}}", "go_goroutines{{{selector}}}")
_FDS = _by_service("process_open_file_descriptors{{{selector}}}", "process_open_fds{{{selector}}}")
_CPU = _by_service(
    "rate(process_cpu_time{{{selector}}}[5m])", "rate(process_cpu_seconds_total{{{selector}}}[5m])", aggregate="sum"
)
_GC_PAUSE = _by_service(
    "rate(runtime_go_gc_pause_total{{{selector}}}[5m])", "rate(go_gc_duration_seconds_sum{{{selector}}}[5m])"
)
# An unset limit reads as the maximum int64 from the Prometheus collector, and is absent over OTLP.
_MEMORY_LIMIT = _by_service("runtime_go_mem_limit{{{selector}}}", "go_gc_gomemlimit_bytes{{{selector}}} < 9e18")
# Containers are named for the service except these two.
_WORKING_SET = (
    "max by (service) (label_replace(label_replace(label_replace("
    f'container_memory_working_set_bytes{{{_CONTAINERS}}}, "service", "$1", "container", "(.+)"),'
    ' "service", "llm-ingress", "container", "ingress"),'
    ' "service", "egress", "container", "proxy"))'
)


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "Go runtime",
        "agentplane-go-runtime",
        "Memory, goroutines, garbage collection and descriptors of each Agentplane Go service. "
        "Replicas and restarts are collapsed to the largest value per service.",
        "go-runtime",
        crosshair=True,
    )
    result.summary(
        1,
        "Services reporting",
        f"count({_RSS})",
        "Services with Go process metrics. Eleven are expected: sampler, actions, history, GitHub Observer, "
        "egress, app, llm-ingress, sessions, environments, mcp-edge and policy-controller.",
    )
    result.summary(2, "Largest process RSS", f"max({_RSS})", "Resident memory of the biggest Go process.", unit="bytes")
    result.summary(3, "Goroutines", f"sum({_GOROUTINES})", "Goroutines summed across services.")
    result.summary(4, "Open descriptors", f"max({_FDS})", "File descriptors held by the busiest process.")
    result.chart(
        0,
        "Process RSS",
        "bytes",
        "Resident memory of each service's Go process, largest replica.",
        (_RSS, "{{service}}"),
        stacked=True,
    )
    result.chart(
        1,
        "Go heap in use",
        "bytes",
        "Heap spans in use. RSS well above this is stacks, runtime metadata or freed memory not yet returned.",
        (_HEAP, "{{service}}"),
    )
    result.chart(
        2,
        "Container memory outside the Go process",
        "bytes",
        "Largest container working set minus largest Go RSS, floored at zero. Child processes such as the "
        "sampler's Codex host show up here; approximate while replicas are being replaced.",
        (f"clamp_min({_WORKING_SET} - on (service) {_RSS}, 0)", "{{service}}"),
    )
    result.chart(
        3,
        "Headroom to GOMEMLIMIT",
        "bytes",
        "Soft memory limit minus RSS. Only services that set GOMEMLIMIT appear; "
        "below zero the garbage collector is already running continuously.",
        (f"{_MEMORY_LIMIT} - on (service) {_RSS}", "{{service}}"),
        min_value=None,
    )
    result.chart(4, "Goroutines", "short", "Live goroutines.", (_GOROUTINES, "{{service}}"))
    result.chart(
        5,
        "GC pause time",
        "percentunit",
        "Share of wall time spent in stop-the-world garbage collection pauses, five-minute rate.",
        (_GC_PAUSE, "{{service}}"),
    )
    result.chart(
        6,
        "Process CPU",
        "suffix: cores",
        "Five-minute CPU consumption of each service's Go process, summed across replicas.",
        (_CPU, "{{service}}"),
    )
    result.chart(7, "Open descriptors", "short", "File descriptors held, largest replica.", (_FDS, "{{service}}"))
    return result.build()
