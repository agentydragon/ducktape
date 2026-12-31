"""The web endpoint on the kube-prometheus-stack Alertmanager Service."""

from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

WEB = ServiceRef(
    name="monitoring-alertmanager",
    port=Port(name="http-web", number=9093),
    pods=Pods(namespace=NAMESPACE, labels=(("alertmanager", "monitoring"), ("app.kubernetes.io/name", "alertmanager"))),
)
