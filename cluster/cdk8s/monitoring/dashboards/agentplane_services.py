"""Core Agentplane service availability and resource demand."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_NS = 'namespace="agentplane-staging"'
_SERVICES = (
    "central-sampler|actions|history-service|llm-ingress|app|github-observer|sessions|environments|mcp-edge|egress"
)
_CONTAINERS = f'{_NS},container=~"central-sampler|actions|history-service|ingress|app|github-observer|sessions|environments|mcp-edge|proxy",pod=~"({_SERVICES})-.+"'


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "Services",
        "agentplane-services",
        "Core staging deployments. Compare availability and restarts with the resources used by each service.",
        "services",
        crosshair=True,
    )
    available = f'kube_deployment_status_replicas_available{{{_NS},deployment=~"{_SERVICES}"}}'
    desired = f'kube_deployment_spec_replicas{{{_NS},deployment=~"{_SERVICES}"}}'
    restarts = f"increase(kube_pod_container_status_restarts_total{{{_CONTAINERS}}}[15m])"
    cpu = f'rate(container_cpu_usage_seconds_total{{{_CONTAINERS},cpu="total"}}[5m])'
    memory = f"container_memory_working_set_bytes{{{_CONTAINERS}}}"
    result.summary(
        1,
        "Unavailable replicas",
        f"sum(clamp_min(max by (deployment) ({desired}) - max by (deployment) ({available}), 0))",
        "Desired less available, floored at zero per deployment.",
        warn=True,
    )
    result.summary(
        2, "Restarts · 15 min", f"sum({restarts})", "Container restarts across selected services.", warn=True
    )
    result.summary(3, "CPU · 5 min", f"sum({cpu})", "Combined CPU consumption.", unit="suffix: cores")
    result.summary(4, "Working set", f"sum({memory})", "Combined container memory working set.", unit="bytes")
    result.chart(
        0,
        "Available replicas",
        "short",
        "Ready-to-serve replicas of core staging deployments.",
        (f"max by (deployment) ({available})", "{{deployment}}"),
    )
    result.chart(
        1,
        "Container restarts · 15 min",
        "short",
        "Rolling 15-minute increase across core service containers. Planned pod replacements do not count as restarts.",
        (f"sum by (container) ({restarts})", "{{container}}"),
        stacked=True,
    )
    result.chart(
        2,
        "CPU usage",
        "suffix: cores",
        "Five-minute CPU usage summed across replicas.",
        (f"sum by (container) ({cpu})", "{{container}}"),
        stacked=True,
    )
    result.chart(
        3,
        "Memory working set",
        "bytes",
        "Container working set summed across replicas.",
        (f"sum by (container) ({memory})", "{{container}}"),
        stacked=True,
    )
    return result.build()
