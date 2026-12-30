"""Daily CPAP card sync to GitLab, KubeVirt gateway, HTTP Service and egress policy.

Hand-written beside the generated output: the card's SOPS Secret, and `image-pins/`, whose
image-automation markers override this chart's placeholder image tags
(cluster/cdk8s/AGENTS.md § the `:tag` Setters marker).
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import Role, RolePolicyRule, k8s
from cilium_crds.io.cilium import (
    CiliumNetworkPolicySpecEgress,
    CiliumNetworkPolicySpecEgressToPorts,
    CiliumNetworkPolicySpecEgressToPortsPorts,
    CiliumNetworkPolicySpecEgressToPortsPortsProtocol,
    CiliumNetworkPolicySpecEgressToServices,
    CiliumNetworkPolicySpecEgressToServicesK8SService,
)
from kubevirt_virtualmachine_crds.io.kubevirt import (
    VirtualMachine,
    VirtualMachineSpecTemplateSpecDomainCpu,
    VirtualMachineSpecTemplateSpecDomainDevicesHostDevices,
    VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts,
    VirtualMachineSpecTemplateSpecDomainResources,
    VirtualMachineSpecTemplateSpecDomainResourcesRequests,
    VirtualMachineSpecTemplateSpecVolumes,
    VirtualMachineSpecTemplateSpecVolumesSecret,
)
from prometheus_operator_crds.com.coreos.monitoring import (
    ServiceMonitor,
    ServiceMonitorSpec,
    ServiceMonitorSpecSelector,
)
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from cluster.cdk8s import agent_access_profiles, cilium, namespaces, node_scheduling, public_web_pki
from cluster.cdk8s.api_resource import custom_resource, named_resource
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.kubevirt.virtual_machine import container_disk_vm, domain_labels
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.vm_image_restart import OPT_IN_ANNOTATION, VmImageRestartController

NAME = "cpap-sync"
NAMESPACE = "cpap-sync"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/cpap-sync"
# The tags come from image-pins/kustomization.yaml.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/cpap-sync:unset"
_GATEWAY_IMAGE = f"{image_automation.GITLAB_REGISTRY}/cpap-gateway:unset"
_SYNC = Pods(namespace=NAMESPACE, labels=(("app.kubernetes.io/name", NAME), ("app.kubernetes.io/component", "sync")))
_GATEWAY = "cpap-gateway"
_GUEST_METRICS = Port(name="node-metrics", number=9100)
_GUEST_METRICS_SERVICE = f"{_GATEWAY}-metrics"
_GUEST = Pods(namespace=NAMESPACE, labels=tuple(domain_labels(_GATEWAY).items()))
_GUEST_METRICS_SERVICE_LABELS = {"app.kubernetes.io/name": _GUEST_METRICS_SERVICE}
# The gateway VM's forwarder listens on 18080; the Service presents it on 80.
_CARD = ServiceRef(name="cpap-card", port=Port(name="http", number=80), pods=_GUEST, target_port=18080)
_GIT_CREDENTIALS = SecretRef(namespace=NAMESPACE, name="cpap-data-gitlab-writer")
_WORKDIR = "/workdir"
_CARD_SECRET = "cpap-ezshare"
CARD_SECRET_FILE = f"cluster/cdk8s/{_CARD_SECRET}.sops.yaml"


def _gateway_vm(chart: Chart) -> VirtualMachine:
    # cpap-gateway-reader exposes the full VM and VMI. Keep secrets in referenced
    # volumes; remove the grant before putting secrets in cloud-init or other fields.
    return container_disk_vm(
        chart,
        "gateway-vm",
        name=_GATEWAY,
        namespace=NAMESPACE,
        annotations={
            OPT_IN_ANNOTATION: "true",
            "description": (
                "Always-on KubeVirt gateway for the CPAP ez Share WiFi card. The USB adapter stays physically "
                "attached to OptiPlex and is passed through to this VM; the VM exposes the card's HTTP API to the sync "
                "Service and filesystem-only metrics to monitoring Alloy."
            ),
        },
        # A stateless VM disk.
        image=_GATEWAY_IMAGE,
        cpu=VirtualMachineSpecTemplateSpecDomainCpu(cores=2),
        resources=VirtualMachineSpecTemplateSpecDomainResources(
            requests={
                # The guest currently has substantial headroom at this size. Keep
                # the appliance small while KubeVirt over-reserves USB host devices
                # as VFIO memory overhead.
                "memory": VirtualMachineSpecTemplateSpecDomainResourcesRequests.from_string("768Mi")
            }
        ),
        # The host the CPAP card's USB WiFi adapter is attached to.
        node_selector=node_scheduling.OPTIPLEX.node_selector,
        ports=[
            VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts(name=_CARD.port.name, port=_CARD.pod_port),
            VirtualMachineSpecTemplateSpecDomainDevicesInterfacesPorts(
                name=_GUEST_METRICS.name, port=_GUEST_METRICS.number
            ),
        ],
        disks={
            "cpapsecret": VirtualMachineSpecTemplateSpecVolumes(
                name="cpap-secret", secret=VirtualMachineSpecTemplateSpecVolumesSecret(secret_name=_CARD_SECRET)
            )
        },
        host_devices=[
            VirtualMachineSpecTemplateSpecDomainDevicesHostDevices(
                name="cpap-wifi", device_name="kubevirt.io/cpap-wifi"
            )
        ],
        # This appliance has no graphical console.
        autoattach_graphics_device=False,
    )


def namespace_chart(app: App) -> Chart:
    chart = Chart(app, "namespace", disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        vpa=Vpa.DISABLED,
        labels={"name": NAMESPACE, "pod-security.kubernetes.io/enforce": "baseline"},
    )
    return chart


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    Role(
        chart,
        "gateway-reader",
        metadata=ApiObjectMetadata(
            name=agent_access_profiles.CPAP_GATEWAY.name, namespace=agent_access_profiles.CPAP_GATEWAY.namespace
        ),
        rules=[
            RolePolicyRule(resources=[named_resource("kubevirt.io", "virtualmachines", _GATEWAY)], verbs=["get"]),
            RolePolicyRule(
                resources=[named_resource("kubevirt.io", "virtualmachineinstances", _GATEWAY)], verbs=["get"]
            ),
            # Migrations have generated names. RBAC cannot filter by spec.vmiName.
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachineinstancemigrations")],
                verbs=["get", "list", "watch"],
            ),
        ],
    )
    agent_access_profiles.bind_static_role(
        chart, agent_access_profiles.CPAP_GATEWAY, agent_access_profiles.HAKU_IDENTITIES
    )
    # The GitLab Workspace reflects the project writer into this namespace.
    k8s.KubeServiceAccount(
        chart,
        "default-service-account",
        metadata=k8s.ObjectMeta(name="default", namespace=NAMESPACE),
        image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
    )
    k8s.KubeCronJob(
        chart,
        "cronjob",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Connects to the ez Share WiFi SD card through the cpap-card gateway Service and syncs all EDF "
                    "data files into the cpap-data GitLab repo (partial clone + commit + push; credentials from "
                    "the cpap-data-gitlab-writer secret)."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="0 10 * * *",
            successful_jobs_history_limit=3,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    backoff_limit=2,
                    template=k8s.PodTemplateSpec(
                        metadata=k8s.ObjectMeta(labels=_SYNC.selector),
                        spec=k8s.PodSpec(
                            restart_policy="OnFailure",
                            node_selector=node_scheduling.OPTIPLEX.node_selector,
                            automount_service_account_token=False,
                            volumes=[
                                k8s.Volume(name="workdir", empty_dir=k8s.EmptyDirVolumeSource()),
                                public_web_pki.VOLUME,
                            ],
                            containers=[
                                k8s.Container(
                                    name="sync",
                                    image=_IMAGE,
                                    # The aspect py_binary launcher materializes its venv under the
                                    # image runfiles directory at startup, so this container needs
                                    # a writable root filesystem despite the other hardening here.
                                    security_context=k8s.SecurityContext(
                                        allow_privilege_escalation=False,
                                        capabilities=k8s.Capabilities(drop=["ALL"]),
                                        seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault"),
                                    ),
                                    args=["--base-url", _CARD.url, "--git-url", "$(GIT_REPO_URL)"],
                                    env=[
                                        # The clone (initial re-seed: the card's full history) lands in
                                        # TMPDIR — keep it on the emptyDir, not the container layer.
                                        k8s.EnvVar(name="TMPDIR", value=_WORKDIR),
                                        public_web_pki.SSL_CERT_FILE,
                                        k8s.EnvVar(name="GIT_SSL_CAINFO", value=public_web_pki.CA_FILE),
                                        _GIT_CREDENTIALS.key("repo_url").env_var("GIT_REPO_URL"),
                                        _GIT_CREDENTIALS.key("username").env_var("GIT_USERNAME"),
                                        _GIT_CREDENTIALS.key("password").env_var("GIT_PASSWORD"),
                                    ],
                                    volume_mounts=[
                                        k8s.VolumeMount(name="workdir", mount_path=_WORKDIR),
                                        public_web_pki.VOLUME_MOUNT,
                                    ],
                                    # git pack-objects on the initial ~0.5-1GB seed push.
                                    resources=container_resources(cpu="100m", memory="128Mi", memory_limit="512Mi"),
                                )
                            ],
                        ),
                    ),
                )
            ),
        ),
    )

    k8s.KubeService(
        chart,
        "card-service",
        metadata=k8s.ObjectMeta(
            name=_CARD.name,
            namespace=_CARD.pods.namespace,
            annotations={
                "description": (
                    "Internal ClusterIP facade for the CPAP card HTTP API exposed by the KubeVirt gateway VM on "
                    "the OptiPlex."
                )
            },
        ),
        spec=k8s.ServiceSpec(type="ClusterIP", selector=_CARD.pods.selector, ports=[_CARD.k8s_service_port()]),
    )
    k8s.KubeService(
        chart,
        "guest-metrics-service",
        metadata=k8s.ObjectMeta(
            name=_GUEST_METRICS_SERVICE,
            namespace=NAMESPACE,
            labels=_GUEST_METRICS_SERVICE_LABELS,
            annotations={"description": "Internal metrics endpoint for the CPAP gateway guest filesystem collector."},
        ),
        spec=k8s.ServiceSpec(type="ClusterIP", selector=_GUEST.selector, ports=[_GUEST_METRICS.k8s_service_port()]),
    )
    ServiceMonitor(
        chart,
        "guest-metrics-monitor",
        metadata=ApiObjectMetadata(
            name=_GUEST_METRICS_SERVICE,
            namespace=NAMESPACE,
            annotations={"description": "Scrapes only the CPAP gateway guest's filesystem metrics."},
        ),
        spec=ServiceMonitorSpec(
            selector=ServiceMonitorSpecSelector(match_labels=_GUEST_METRICS_SERVICE_LABELS),
            endpoints=[Endpoint.plain(port=_GUEST_METRICS.name)],
        ),
    )
    NetworkPolicy(
        chart,
        "guest-metrics-ingress",
        metadata=ApiObjectMetadata(
            name="guest-metrics-ingress",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Only the sync Job may connect, to the card bridge. The node-local Alloy scrapes "
                    "the guest filesystem metrics as the local host."
                )
            },
        ),
        endpoint_selector=_GUEST.selector,
        ingress=[
            # Adding ingress isolation to the virt-launcher also covers the existing
            # cpap-card Service path, whose only in-cluster client is the sync Job.
            # No rule for metrics scraping: the gateway runs on optiplex (Talos), where
            # alloy-talos reaches it as the local host.
            _SYNC.admit(_CARD.pod_port)
        ],
    )
    PrometheusRule(
        chart,
        "prometheusrule",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PrometheusRuleSpec(
            groups=[
                group(
                    NAME,
                    [
                        # The card is only in range while the CPAP is home, and it travels, so failed
                        # runs are routine. Three weeks without one success is not.
                        Rule.alert(
                            "CpapSyncStale",
                            f'time() - kube_cronjob_status_last_successful_time{{namespace="{NAMESPACE}", cronjob="{NAME}"}}'
                            " > 21 * 86400",
                            for_="1h",
                            labels={"severity": "warning"},
                            summary="cpap-sync has not succeeded in 3 weeks",
                            description=(
                                "No CPAP data has reached the cpap-data repo in over 21 days. If the CPAP has been home, "
                                "check the gateway's state in Loki: "
                                '{namespace="cpap-sync", container="guest-console-log"} |= "cpap-gateway-health".\n'
                            ),
                        ),
                        # Home Assistant's presence separates "the CPAP is away" from "the gateway is
                        # broken": three days without a sync while Rai was home most of that time.
                        Rule.alert(
                            "CpapSyncFailingWhileHome",
                            f'(time() - kube_cronjob_status_last_successful_time{{namespace="{NAMESPACE}", cronjob="{NAME}"}}'
                            " > 3 * 86400)"
                            ' and on () (avg_over_time(max(hass_person_state{entity="person.rai"})[3d:15m]) > 0.5)',
                            for_="1h",
                            labels={"severity": "warning"},
                            summary="cpap-sync has failed for 3 days while Rai was home",
                            description=(
                                "Rai was home for most of the last 3 days, so the CPAP card should have been in range, "
                                "yet no sync succeeded. The gateway's WiFi is the likely fault; check "
                                '{namespace="cpap-sync", container="guest-console-log"} |= "cpap-gateway-health".\n'
                            ),
                        ),
                    ],
                )
            ]
        ),
    )
    gateway = _gateway_vm(chart)
    VmImageRestartController(chart, "vm-image-restart-controller", target_vm=gateway)
    NetworkPolicy(
        chart,
        "egress",
        metadata=ApiObjectMetadata(
            name="egress",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "The sync Job may resolve DNS, reach the in-cluster CPAP gateway Service, and push to GitLab "
                    "through the cluster gateway."
                )
            },
        ),
        endpoint_selector={"app.kubernetes.io/name": NAME},
        egress=[
            cilium.dns_egress(),
            # The Service is port 80, but Cilium enforces the translated backend
            # targetPort after socket-level load balancing (18080). See
            # cluster/docs/cilium_network_policy.md.
            CiliumNetworkPolicySpecEgress(
                to_services=[
                    CiliumNetworkPolicySpecEgressToServices(
                        k8_s_service=CiliumNetworkPolicySpecEgressToServicesK8SService(
                            service_name=_CARD.name, namespace=_CARD.pods.namespace
                        )
                    )
                ],
                to_ports=[
                    CiliumNetworkPolicySpecEgressToPorts(
                        ports=[
                            CiliumNetworkPolicySpecEgressToPortsPorts(
                                port=str(_CARD.pod_port), protocol=CiliumNetworkPolicySpecEgressToPortsPortsProtocol.TCP
                            )
                        ]
                    )
                ],
            ),
            # cpap-card is backed by a KubeVirt virt-launcher rather than an ordinary
            # Deployment pod.  On this cluster's Cilium/KubeVirt path, toServices
            # compiles to the right selector but does not install a usable BPF allow
            # for the translated backend connection.  Keep the Service rule above for
            # the facade contract and explicitly authorize the stable VMI identity.
            _CARD.egress(),
            # gitlab.allegedly.works resolves to cluster Gateway nodes.
            EgressRule.to_entities(Entity.CLUSTER, ports=[443]),
        ],
    )
    return chart
