"""PromQL for attaching the Kubernetes node to metrics scraped from a pod."""


def pod_node_join(*matchers: str) -> str:
    """Collapse duplicate kube-state-metrics scrapes before joining by namespace and pod."""
    labels = ",".join(matchers)
    return f"on (namespace, pod) group_left (node) max by (namespace, pod, node) (kube_pod_info{{{labels}}})"


NODE_EXPORTER_POD = 'pod=~"prometheus-node-exporter-.+"'
NODE_EXPORTER_LABELS = f'namespace="monitoring",{NODE_EXPORTER_POD}'
NODE_EXPORTER_JOIN = pod_node_join(NODE_EXPORTER_LABELS)
