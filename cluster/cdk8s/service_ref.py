"""Identity-only references to a Service, its ports and the Pods behind it, declared once by the
module that builds them and projected into each dialect by methods: container and Service ports,
the client's address, ServiceMonitor specs, and the Cilium rules on either side of a connection.

A reference holds names and the addresses derived from them, never spec.
"""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s_plus_34 import ContainerPort, Protocol, ServicePort, k8s
from cilium_crds.io.cilium import CiliumNetworkPolicySpecEgress, CiliumNetworkPolicySpecIngress
from prometheus_operator_crds.com.coreos.monitoring import (
    ServiceMonitorSpec,
    ServiceMonitorSpecEndpoints,
    ServiceMonitorSpecSelector,
)

from cluster.cdk8s.providers.cilium.network_policy import EgressRule, IngressRule
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint


@dataclass(frozen=True)
class Port:
    """A named TCP port. Its Service port targets the container port of the same number; a Service
    whose Pods listen elsewhere states that on its `ServiceRef.target_port`."""

    name: str
    number: int

    def container_port(self) -> ContainerPort:
        return ContainerPort(name=self.name, number=self.number, protocol=Protocol.TCP)

    def service_port(self) -> ServicePort:
        return ServicePort(name=self.name, port=self.number, target_port=self.number, protocol=Protocol.TCP)

    def k8s_container_port(self) -> k8s.ContainerPort:
        return k8s.ContainerPort(name=self.name, container_port=self.number, protocol="TCP")

    def k8s_service_port(self, *, target_port: int | None = None) -> k8s.ServicePort:
        return k8s.ServicePort(
            name=self.name,
            port=self.number,
            target_port=k8s.IntOrString.from_number(self.number if target_port is None else target_port),
            protocol="TCP",
        )


@dataclass(frozen=True)
class Pods:
    """Pods by namespace and labels. No labels means every Pod in the namespace."""

    namespace: str
    labels: tuple[tuple[str, str], ...]

    @staticmethod
    def for_app(*, namespace: str, name: str) -> Pods:
        return Pods(namespace=namespace, labels=(("app.kubernetes.io/name", name),))

    @property
    def selector(self) -> dict[str, str]:
        return dict(self.labels)

    @property
    def cilium_namespace(self) -> dict[str, str]:
        return {"k8s:io.kubernetes.pod.namespace": self.namespace}

    @property
    def cilium(self) -> dict[str, str]:
        """The endpoint labels a Cilium rule matches these Pods by."""
        return self.cilium_namespace | self.selector

    def admit(self, *ports: int) -> CiliumNetworkPolicySpecIngress:
        """The server-side rule letting these Pods in; the server passes its own `pod_port`."""
        return IngressRule.from_endpoints(self.cilium, ports=ports)


@dataclass(frozen=True)
class _Service:
    name: str
    port: Port  # the Service port clients dial: `url` and an HTTPRoute backendRef
    pods: Pods

    @property
    def labels(self) -> dict[str, str]:
        """The Service's own labels; a ServiceMonitor selects on these."""
        return self.pods.selector

    def service_monitor_spec(self, *endpoints: ServiceMonitorSpecEndpoints) -> ServiceMonitorSpec:
        """Select this Service's labels. Our default is one plain `/metrics` endpoint on this
        named port; supplied typed endpoints keep their authentication and scrape options.
        The caller supplies the ServiceMonitor's metadata and namespace.
        """
        return ServiceMonitorSpec(
            selector=ServiceMonitorSpecSelector(match_labels=self.labels),
            endpoints=list(endpoints) or [Endpoint.plain(port=self.port.name)],
        )

    @property
    def host(self) -> str:
        return f"{self.name}.{self.pods.namespace}.svc"

    @property
    def fqdn(self) -> str:
        """For a host compared as a string, and for a client in a hostNetwork Pod, which does not
        get the cluster search path."""
        return f"{self.host}.cluster.local"

    @property
    def authority(self) -> str:
        """Fully qualified host and Service port for clients and proxy route matching."""
        return f"{self.fqdn}:{self.port.number}"

    @property
    def url(self) -> str:
        return f"http://{self.host}:{self.port.number}"


@dataclass(frozen=True)
class ServiceRef(_Service):
    """A Service and the Pods behind it. A Service with several ports is several ServiceRefs
    sharing `name` and `pods`."""

    target_port: int | None = None  # the Pods' port where it differs from `port` (a Helm chart's 80 -> 8080)

    @staticmethod
    def for_app(*, namespace: str, name: str, port: Port, target_port: int | None = None) -> ServiceRef:
        """The Service name is also the Pods' app.kubernetes.io/name."""
        return ServiceRef(
            name=name, port=port, pods=Pods.for_app(namespace=namespace, name=name), target_port=target_port
        )

    @staticmethod
    def grpc_service(*, namespace: str, name: str) -> ServiceRef:
        """The gRPC Service (port 8080) named after its Pods."""
        return ServiceRef.for_app(namespace=namespace, name=name, port=Port(name="grpc", number=8080))

    @staticmethod
    def http_service(*, namespace: str, name: str) -> ServiceRef:
        """The HTTP Service (port 8080) named after its Pods."""
        return ServiceRef.for_app(namespace=namespace, name=name, port=Port(name="http", number=8080))

    @property
    def pod_port(self) -> int:
        return self.port.number if self.target_port is None else self.target_port

    def container_port(self) -> ContainerPort:
        return Port(name=self.port.name, number=self.pod_port).container_port()

    def k8s_container_port(self) -> k8s.ContainerPort:
        return Port(name=self.port.name, number=self.pod_port).k8s_container_port()

    def service_port(self) -> ServicePort:
        """This port on the Service, targeting the Pods' port."""
        return ServicePort(name=self.port.name, port=self.port.number, target_port=self.pod_port, protocol=Protocol.TCP)

    def k8s_service_port(self) -> k8s.ServicePort:
        """`service_port` as a `k8s.ServicePort`."""
        return self.port.k8s_service_port(target_port=self.pod_port)

    def egress(self) -> CiliumNetworkPolicySpecEgress:
        """The client's rule. Cilium matches after socket-LB translation, so it names the Pods' port."""
        return EgressRule.to_endpoints(self.pods.cilium, self.pod_port)

    def k8s_egress(self, *, same_namespace: bool = False) -> CiliumNetworkPolicySpecEgress:
        """Restrict Cilium's label source to Kubernetes. Omit the namespace selector
        only when a namespaced policy already scopes the peer to its own namespace."""
        labels = {f"k8s:{key}": value for key, value in self.pods.labels}
        if not same_namespace:
            labels = self.pods.cilium_namespace | labels
        return EgressRule.to_endpoints(labels, self.pod_port)


@dataclass(frozen=True)
class HostNetworkServiceRef(_Service):
    """A Service in front of hostNetwork Pods. Cilium identifies their traffic by node, not by
    endpoint, so there is no `egress()`: a client admits the node entities on `port`."""
