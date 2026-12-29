"""Agentplane environment CPU and memory usage."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

# The environments controller labels every environment Pod with the
# controller-assigned Environment UID (agentplane.allegedly.works/sandbox-uid); the
# app calls these workloads Environments, and this dashboard uses that name
# while the wire label keeps its Sandbox spelling. kube-state-metrics exports
# the allowlisted label on kube_pod_labels. cAdvisor series carry no pod
# labels, so this join is what attributes container usage to an environment:
# it collapses duplicate kube-state-metrics scrapes and carries the
# environment name across. The label value is one per Pod, so the join adds
# no series cardinality.
_ENVIRONMENT_LABEL = "label_agentplane_allegedly_works_sandbox_uid"
_ENVIRONMENT_JOIN = (
    f"on (namespace, pod) group_left({_ENVIRONMENT_LABEL}) "
    f"max by (namespace, pod, {_ENVIRONMENT_LABEL}) "
    f'(kube_pod_labels{{{_ENVIRONMENT_LABEL}!=""}})'
)
_CONTAINERS = 'container!="",container!="POD"'
_CPU_RATE = f'rate(container_cpu_usage_seconds_total{{{_CONTAINERS},cpu="total"}}[5m])'
_WORKING_SET = f"container_memory_working_set_bytes{{{_CONTAINERS}}}"
_ENVIRONMENT_LEGEND = "{{" + _ENVIRONMENT_LABEL + "}}"


def _per_environment(expr: str) -> str:
    return f"sum by ({_ENVIRONMENT_LABEL}) ({expr} * {_ENVIRONMENT_JOIN})"


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "Environments",
        "agentplane-environments",
        "CPU and memory used by agentplane environments. Each environment runs as a Pod "
        "(KubeVirt environments through their launcher Pods, where the host-side "
        "process footprint stands in for guest usage), and cAdvisor container usage is "
        "joined to the controller-set agentplane.allegedly.works/sandbox-uid label on "
        "kube_pod_labels. An environment leaves the panels when its Pod stops reporting.",
        "environments",
        crosshair=True,
    )
    cpu = _per_environment(_CPU_RATE)
    memory = _per_environment(_WORKING_SET)
    result.summary(
        1,
        "Reporting environments",
        f"count({memory})",
        "Environments whose containers currently report a memory working set.",
    )
    result.summary(
        2,
        "CPU · 5 min",
        f"sum({cpu})",
        "Five-minute CPU rates summed across every reporting environment's containers.",
        unit="suffix: cores",
    )
    result.summary(
        3,
        "Working set",
        f"sum({memory})",
        "Container memory working sets summed across every reporting environment.",
        unit="bytes",
    )
    result.summary(
        4,
        "Largest working set",
        f"max({memory})",
        "The largest single-environment working set right now.",
        unit="bytes",
    )
    result.chart(
        0,
        "CPU usage · per environment",
        "suffix: cores",
        "Five-minute CPU rates summed across each environment's containers, stacked into "
        "the combined total. One band per environment.",
        (cpu, _ENVIRONMENT_LEGEND),
        stacked=True,
    )
    result.chart(
        1,
        "Memory working set · per environment",
        "bytes",
        "Container memory working sets summed across each environment's containers, "
        "stacked into the combined total. One band per environment.",
        (memory, _ENVIRONMENT_LEGEND),
        stacked=True,
    )
    result.chart(
        2,
        "CPU usage · all environments",
        "suffix: cores",
        "Combined five-minute CPU rate across environments.",
        (f"sum({cpu})", "All environments"),
    )
    result.chart(
        3,
        "Memory working set · all environments",
        "bytes",
        "Combined container memory working set across environments.",
        (f"sum({memory})", "All environments"),
    )
    return result.build()
