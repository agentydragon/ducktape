"""Read-only BuildBuddy queue observer, deployed beside the KVM executor credential."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import Cpu, k8s
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor, ServiceMonitorSpecEndpoints

from cluster.cdk8s import cilium
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy, isolate_ingress
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "buildbuddy-queue-observer"
NAMESPACE = "buildbuddy-executor"
OUTPUT_DIR = f"{GENERATED_ROOT}/agents/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/agents/{NAME}-image-pins"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/{NAME}:unset"
_LABELS = {"app.kubernetes.io/name": NAME}
_METRICS = Port(name="metrics", number=8080)
SERVICE = ServiceRef.for_app(namespace=NAMESPACE, name=NAME, port=_METRICS)
_API_KEY = SecretRef(namespace=NAMESPACE, name="buildbuddy-api-key").key("api-key")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    k8s.KubeDeployment(
        chart,
        "deployment",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            labels=_LABELS,
            annotations={
                "description": (
                    "Read-only queue observation from BuildBuddy's SearchInvocation, GetExecution, and"
                    " SearchExecution RPCs. Uses the existing executor API key and has no Kubernetes API access."
                )
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            selector=k8s.LabelSelector(match_labels=_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_LABELS),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    security_context=k8s.PodSecurityContext(
                        run_as_non_root=True,
                        run_as_user=1000,
                        run_as_group=1000,
                        seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                    ),
                    containers=[
                        k8s.Container(
                            name="observer",
                            image=_IMAGE,
                            security_context=k8s.SecurityContext(
                                allow_privilege_escalation=False,
                                read_only_root_filesystem=True,
                                capabilities=k8s.Capabilities(drop=["ALL"]),
                            ),
                            ports=[SERVICE.k8s_container_port()],
                            env=[_API_KEY.env_var("BUILDBUDDY_API_KEY")],
                            resources=container_resources(
                                cpu=Cpu.millis(50).amount,
                                memory=Size.mebibytes(128).as_string(),
                                memory_limit=Size.mebibytes(256).as_string(),
                            ),
                            readiness_probe=k8s.Probe(
                                http_get=k8s.HttpGetAction(
                                    path="/healthz", port=k8s.IntOrString.from_string(_METRICS.name)
                                ),
                                period_seconds=10,
                            ),
                            liveness_probe=k8s.Probe(
                                http_get=k8s.HttpGetAction(
                                    path="/healthz", port=k8s.IntOrString.from_string(_METRICS.name)
                                ),
                                period_seconds=20,
                            ),
                        )
                    ],
                ),
            ),
        ),
    )
    k8s.KubeService(
        chart,
        "metrics-service",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE, labels=SERVICE.labels),
        spec=k8s.ServiceSpec(selector=SERVICE.pods.selector, ports=[SERVICE.k8s_service_port()], type="ClusterIP"),
    )
    ServiceMonitor(
        chart,
        "service-monitor",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=SERVICE.service_monitor_spec(ServiceMonitorSpecEndpoints(port=_METRICS.name, interval="15s")),
    )
    NetworkPolicy(
        chart,
        "network-policy",
        metadata=ApiObjectMetadata(
            name=NAME,
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Allows DNS lookup of app.buildbuddy.io and HTTPS only to app.buildbuddy.io:443."
                    " Ingress is denied except node-local health checks and metrics scraping."
                )
            },
        ),
        endpoint_selector=_LABELS,
        ingress=isolate_ingress(),
        egress=[cilium.dns_egress(resolves=["app.buildbuddy.io"]), EgressRule.to_fqdns("app.buildbuddy.io")],
    )
    return chart


def flux_deployment(
    flux_chart: Chart,
    directory: RenderedDirectory,
    executor: Kustomization,
    monitoring_crds: Kustomization,
    image_automation_kustomization: Kustomization,
) -> Kustomization:
    """Wait for the owned Secret, ServiceMonitor CRD, and the GitLab ImagePolicy."""
    return flux_kustomization(
        flux_chart,
        NAME,
        directory,
        timeout="5m",
        depends_on=flux_kustomization_depends_on_many(executor, monitoring_crds, image_automation_kustomization),
        description="Read-only BuildBuddy queue and execution metrics for KVM capacity recommendations.",
    )
