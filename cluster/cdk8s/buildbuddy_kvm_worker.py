"""The VM-isolated BuildBuddy workers for opt-in KVM tests."""

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import Cpu, Role, RolePolicyRule, k8s
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecIgnore, KustomizationSpecIgnoreTarget
from keda_scaledobject_crds.sh import keda
from kubevirt_virtualmachinepool_crds.io.kubevirt.pool import (
    VirtualMachinePool,
    VirtualMachinePoolSpec,
    VirtualMachinePoolSpecMaxUnavailable,
    VirtualMachinePoolSpecSelector,
    VirtualMachinePoolSpecVirtualMachineTemplate,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplates,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpec,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecSource,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorage,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorageResources,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorageResourcesRequests,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinity,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinity,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecution,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTerms,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTermsMatchExpressions,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainCpu,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainCpuFeatures,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResources,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesLimits,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesRequests,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbe,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGet,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGetHttpHeaders,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGetPort,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecTolerations,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumes,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesConfigMap,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesDataVolume,
    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesSecret,
)
from prometheus_operator_crds.com.coreos.monitoring import (
    ServiceMonitor,
    ServiceMonitorSpec,
    ServiceMonitorSpecSelector,
)
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import (
    PrometheusRule,
    PrometheusRuleSpec,
    PrometheusRuleSpecGroups,
)
from python.runfiles import Runfiles

from cluster.cdk8s import agent_access_profiles, cilium, goldilocks, node_scheduling, piraeus_storage
from cluster.cdk8s.api_resource import custom_resource, named_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.kubevirt.virtual_machine_pool import container_disk_pool_template
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.oci_cache import zot
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy, isolate_ingress
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint
from cluster.cdk8s.service_ref import Port

NAME = "buildbuddy-kvm-worker"
NAMESPACE = "buildbuddy-executor"
# The executor serves Prometheus metrics here (BuildBuddy's default monitoring port), on the guest.
_METRICS = Port(name="metrics", number=9090)
_NODE_METRICS = Port(name="node-metrics", number=9100)
_SCRAPE_PORTS = (_METRICS, _NODE_METRICS)
_METRICS_SERVICE = f"{NAME}-metrics"
# Leave time after BuildBuddy's 24h action timeout for guest services and poweroff.
_VM_SHUTDOWN_GRACE_SECONDS = 87_000
_MIN_REPLICA_COUNT = 2
_MAX_REPLICA_COUNT = 8
# Selects every worker's pods for one Service, whatever their names.
_WORKER_LABELS = {"app.kubernetes.io/part-of": NAME}
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}"
AUTOSCALER_NAME = f"{NAME}-autoscaler"
AUTOSCALER_OUTPUT_DIR = f"{GENERATED_ROOT}/{AUTOSCALER_NAME}"

# One task can have reservations on several executors. This is a demand proxy,
# not a count of distinct queued tasks. The assigned CPU gauge is present even
# before the first task; the queue gauge is created only after a group queues.
_METRICS_TARGET = f'namespace="{NAMESPACE}",service="{_METRICS_SERVICE}",endpoint="{_METRICS.name}"'
_WORKER_POD_INFO = f'kube_pod_info{{namespace="{NAMESPACE}",created_by_kind="VirtualMachineInstance",created_by_name=~"{NAME}-[0-9]+"}}'
_WORKER_PODS = f"max by (namespace, pod) ({_WORKER_POD_INFO})"
_UP = f"up{{{_METRICS_TARGET}}}"
_REGISTERED = f'buildbuddy_health_check_status{{{_METRICS_TARGET},health_check_name="registered_to_scheduler"}}'
_HEALTHY_WORKERS = (
    f"({_UP} == 1) and (time() - timestamp({_UP}) < 180) "
    f"and on (namespace, pod) ({_REGISTERED} == 1) "
    f"and on (namespace, pod) (time() - timestamp({_REGISTERED}) < 180) "
    f"and on (namespace, pod) ({_WORKER_PODS})"
)
_ASSIGNED_CPU_METRIC = f"buildbuddy_remote_execution_assigned_milli_cpu{{{_METRICS_TARGET}}}"
_ASSIGNED_CPU = (
    f"{_ASSIGNED_CPU_METRIC} and (time() - timestamp({_ASSIGNED_CPU_METRIC}) < 180)"
    f" and on (namespace, pod) ({_HEALTHY_WORKERS})"
)
_QUEUE = f"buildbuddy_remote_execution_queue_length{{{_METRICS_TARGET}}} and on (namespace, pod) ({_HEALTHY_WORKERS})"
_POOL_REPLICAS = f'kube_customresource_kubevirt_vmpool_desired_replicas{{namespace="{NAMESPACE}",name="{NAME}"}}'
_DESIRED_REPLICAS = f"max({_POOL_REPLICAS} and (time() - timestamp({_POOL_REPLICAS}) < 180))"
_REPORTING_WORKERS = f"(count(({_ASSIGNED_CPU})) or vector(0))"
# Missing workers veto scale-down, but a stuck VM must not block scale-up.
# Without fresh pool state, return no recommendation so KEDA holds.
_OBSERVED_DEMAND = f"sum(clamp_max(({_ASSIGNED_CPU}), 1)) + (sum(({_QUEUE})) or vector(0))"
_DEMAND_FLOOR = f"({_DESIRED_REPLICAS} unless ({_REPORTING_WORKERS} == {_DESIRED_REPLICAS})) or vector(0)"
_DEMAND_QUERY = (
    f"(clamp_min(({_OBSERVED_DEMAND}), scalar({_DEMAND_FLOOR})) and {_DESIRED_REPLICAS}) or {_DESIRED_REPLICAS}"
)
# The KubeVirt suite requests 5 GiB. The executor advertises 7 GiB and
# limits paused runners to 2 GiB, leaving 1 GiB for the guest OS.
_MEMORY = Size.gibibytes(8)
_NESTED_VIRT_FEATURES = ("svm", "vmx")
# Fresh-boot and workload evidence for this manual pin: devinfra/buildbuddy/kvm/x/nixos_worker_qualification/results.md.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/buildbuddy-kvm-worker-spike@sha256:21df8d193ec6d68d5b1a596b49ef18318cc26019560694ed16462aa6e64a87ff"
_HTTPS_HOSTS = ("remote.buildbuddy.io",)


def _fresh(selector: str, max_age_seconds: int = 180) -> str:
    return f"({selector} and (time() - timestamp({selector}) < {max_age_seconds}))"


def _shadow_scaling_rules() -> PrometheusRuleSpecGroups:
    """Model one extra worker for a waiting KubeVirt-sized action."""
    guest = f'namespace="{NAMESPACE}",service="{_METRICS_SERVICE}",endpoint="{_NODE_METRICS.name}"'
    fs = f'node_filesystem_avail_bytes{{{guest},mountpoint="/buildbuddy"}}'
    deleting = f'kube_pod_deletion_timestamp{{namespace="{NAMESPACE}"}}'
    # Track the four checks independently of any extra checks a later executor may add.
    checks = "executor_disk_usage|grpc_app_connection|grpc_cache_connection|registered_to_scheduler"
    health = _fresh(f'buildbuddy_health_check_status{{{_METRICS_TARGET},health_check_name=~"{checks}"}}')
    per_check = f"min by (namespace, pod, health_check_name) ({health})"
    per_pod = "by (namespace, pod)"
    fit_metric = "buildbuddy_kvm_worker:fits_vm_suite"

    def free(resource: str) -> str:
        available = _fresh(f"buildbuddy_remote_execution_assignable_{resource}{{{_METRICS_TARGET}}}")
        assigned = _fresh(f"buildbuddy_remote_execution_assigned_{resource}{{{_METRICS_TARGET}}}")
        return f"(max {per_pod} ({available}) - max {per_pod} ({assigned}))"

    # Boolean comparisons preserve a reported zero. An absent input drops the pod,
    # so count(fit) measures coverage and sum(fit) counts workers with headroom.
    # BuildBuddy parses the suite's EstimatedFreeDiskBytes=30GB as 30 GiB.
    fit = (
        f"({free('milli_cpu')} >= bool 4000)\n"
        f"* ({free('ram_bytes')} >= bool {5 * 1024**3})\n"
        f"* (min {per_pod} ({_fresh(fs)}) >= bool {30 * 1024**3})\n"
        f"* min {per_pod} ({per_check})\n"
        f"and (count {per_pod} ({per_check}) == 4)\n"
        f"and on (namespace, pod) ({_fresh(_REGISTERED)} == 1)\n"
        f"and on (namespace, pod) ({_fresh(_UP)} == 1)\n"
        f"and on (namespace, pod) ({_fresh(f'up{{{guest}}}')} == 1)\n"
        f"and on (namespace, pod) {_fresh(_WORKER_POD_INFO)}\n"
        f"unless on (namespace, pod) {deleting}"
    )
    covered = _fresh(fit_metric)
    queue = _fresh(f"buildbuddy_remote_execution_queue_length{{{_METRICS_TARGET}}}")
    waiting = f"sum({queue} and on (namespace, pod) {covered}) > 0"
    busy = f"sum((max {per_pod} ({_fresh(_ASSIGNED_CPU_METRIC)}) > bool 0) and {covered})"

    # A missing queue series is normal before a worker's first reservation.
    # With a queue, hold when an existing worker can fit the suite. Otherwise
    # propose one more VM. With all queues empty, release idle workers.
    def target_for(increment: int) -> str:
        scale_up = f"(sum({covered}) == bool 0)" if increment == 1 else f"({increment} * (sum({covered}) == bool 0))"
        return (
            f"clamp((({_DESIRED_REPLICAS} + {scale_up}) and ({waiting}))\n"
            f"  or ({busy}), {_MIN_REPLICA_COUNT}, {_MAX_REPLICA_COUNT})\n"
            f"and (count({covered}) == {_DESIRED_REPLICAS})\n"
            f"or {_DESIRED_REPLICAS}"
        )

    observer_pool = 'pool="kvm-vm"'
    observer_fresh_seconds = 75
    last_success_metric = f"buildbuddy_observer_last_success_timestamp_seconds{{{observer_pool}}}"
    scan_complete_metric = f"buildbuddy_observer_scan_complete{{{observer_pool}}}"
    last_success = _fresh(last_success_metric, observer_fresh_seconds)
    last_success_recent = (
        f"({last_success} and (time() - {last_success} < {observer_fresh_seconds}) and (time() - {last_success} >= 0))"
    )
    observer_identity = "pool, namespace, pod, instance"
    scan_complete = (
        f"{_fresh(scan_complete_metric, observer_fresh_seconds)} and on ({observer_identity}) ({last_success_recent})"
    )

    def scalar_or_zero(expression: str) -> str:
        return f"(({expression}) or vector(0))"

    def suite_coverage(metric_name: str) -> str:
        metric = f'{metric_name}{{{observer_pool},suite="kubevirt"}}'
        from_active_observer = (
            f"{_fresh(metric, observer_fresh_seconds)} and on ({observer_identity}) ({last_success_recent})"
        )
        return scalar_or_zero(f"count({from_active_observer})")

    last_success_count = scalar_or_zero(f"count({last_success})")
    last_success_recent_count = scalar_or_zero(f"count({last_success_recent})")
    scan_count = scalar_or_zero(f"count({scan_complete})")
    scan_sum = scalar_or_zero(f"sum({scan_complete})")
    coverage_checks = [
        suite_coverage(f"buildbuddy_observer_{name}")
        for name in ("pending_executions", "running_executions", "uncertain_executions", "oldest_pending_seconds")
    ]
    observer_valid = (
        f"({last_success_count} == bool 1) * ({last_success_recent_count} == bool 1) "
        f"* ({scan_count} == bool 1) * ({scan_sum} == bool 1)"
        + "".join(f" * ({coverage} == bool 1)" for coverage in coverage_checks)
    )
    observer_valid_metric = "buildbuddy_kvm:observer_snapshot_valid"
    observer_demand_metric = "buildbuddy_kvm:observer_distinct_demand"
    observer_uncertain_metric = "buildbuddy_kvm:observer_uncertain_executions"
    valid_snapshot = f"{observer_valid_metric} == 1"

    def observer_total(metric_name: str) -> str:
        metric = f'{metric_name}{{{observer_pool},suite="kubevirt"}}'
        from_active_observer = (
            f"{_fresh(metric, observer_fresh_seconds)} and on ({observer_identity}) ({last_success_recent})"
        )
        return f"sum({from_active_observer})"

    observed_running = observer_total("buildbuddy_observer_running_executions")
    observed_pending = observer_total("buildbuddy_observer_pending_executions")
    observed_uncertain = observer_total("buildbuddy_observer_uncertain_executions")
    observed_demand = f"({observed_running} + {observed_pending})"
    busy_workers = scalar_or_zero(
        f"sum((max {per_pod} ({_fresh(_ASSIGNED_CPU_METRIC)}) > bool 0) and on (namespace, pod) ({_HEALTHY_WORKERS}))"
    )
    # Uncertain executions or incomplete worker metrics preserve desired capacity
    # against a downscale. Complete observer evidence can still request growth.
    hold_down = (
        f"clamp_max((sum({_fresh(observer_uncertain_metric, observer_fresh_seconds)}) > bool 0) + "
        f"({_REPORTING_WORKERS} != bool {_DESIRED_REPLICAS}), 1)"
    )
    recent_observer_valid = _fresh(observer_valid_metric, observer_fresh_seconds)
    recent_observer_demand = _fresh(observer_demand_metric, observer_fresh_seconds)
    recent_observer_uncertain = _fresh(observer_uncertain_metric, observer_fresh_seconds)
    valid_observer_count = scalar_or_zero(f"count({recent_observer_valid})")
    valid_observer_sum = scalar_or_zero(f"sum({recent_observer_valid})")
    demand_count = scalar_or_zero(f"count({recent_observer_demand})")
    uncertain_count = scalar_or_zero(f"count({recent_observer_uncertain})")
    valid_observer = (
        f"(({valid_observer_count} == bool 1) * ({valid_observer_sum} == bool 1) "
        f"* ({demand_count} == bool 1) * ({uncertain_count} == bool 1))"
    )
    demand = scalar_or_zero(f"sum({recent_observer_demand})")
    # Use the larger of distinct running + pending executions and reported busy
    # workers. Their sets overlap, so summing them would double-count running work.
    busy_or_observed = f"clamp_min({demand}, scalar({busy_workers}))"
    distinct_candidate = f"clamp({busy_or_observed}, {_MIN_REPLICA_COUNT}, {_MAX_REPLICA_COUNT})"
    guarded_candidate = f"clamp_min({distinct_candidate}, scalar({_DESIRED_REPLICAS} * {hold_down}))"
    distinct_target = (
        f"({guarded_candidate} and on() ({valid_observer} == 1) and on() {_DESIRED_REPLICAS})\n"
        f"or on() ({_DESIRED_REPLICAS} and on() ({valid_observer} == 0))"
    )

    return group(
        f"{NAME}-shadow",
        [
            Rule.record(fit_metric, fit),
            Rule.record(observer_valid_metric, observer_valid),
            Rule.record(observer_demand_metric, f"({observed_demand}) and on() ({valid_snapshot})"),
            Rule.record(observer_uncertain_metric, f"({observed_uncertain}) and on() ({valid_snapshot})"),
            Rule.record("buildbuddy_kvm:shadow_target_workers", target_for(1)),
            Rule.record("buildbuddy_kvm:shadow_pair_target_workers", target_for(2)),
            Rule.record("buildbuddy_kvm:shadow_distinct_target_workers", distinct_target),
        ],
    )


def _pool_worker_template(*, image_pull_secret: str) -> VirtualMachinePoolSpecVirtualMachineTemplate:
    """One worker: a VM with a per-VM SSD work disk, in the pool's template types."""
    # buildbuddy-kvm-pool-reader exposes this entire template. Keep the API key in a
    # referenced Secret; remove the grant before embedding secrets here or in cloud-init.
    return container_disk_pool_template(
        labels=_WORKER_LABELS,
        image=_IMAGE,
        image_pull_secret=image_pull_secret,
        cpu=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainCpu(
            cores=4,
            model="host-passthrough",
            features=[
                VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainCpuFeatures(
                    name=feature, policy="optional"
                )
                for feature in _NESTED_VIRT_FEATURES
            ],
        ),
        # Reserve the observed sustained demand while allowing all four vCPUs to burst.
        # Sizing evidence: devinfra/buildbuddy/debug/kvm_pool_rollout/2026_11_16_kvm_pool_capacity.md.
        resources=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResources(
            requests={
                "cpu": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesRequests.from_string(
                    Cpu.units(2).amount
                ),
                "memory": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesRequests.from_string(
                    _MEMORY.as_string()
                ),
            },
            limits={
                "cpu": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesLimits.from_string(
                    Cpu.units(4).amount
                ),
                "memory": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecDomainResourcesLimits.from_string(
                    _MEMORY.as_string()
                ),
            },
        ),
        tolerations=[
            VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecTolerations(
                key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
            )
        ],
        affinity=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinity(
            node_affinity=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinity(
                required_during_scheduling_ignored_during_execution=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecution(
                    node_selector_terms=[
                        VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTerms(
                            match_expressions=[
                                VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTermsMatchExpressions(
                                    key=f"cpu-feature.node.kubevirt.io/{feature}", operator="In", values=["true"]
                                )
                            ]
                        )
                        for feature in _NESTED_VIRT_FEATURES
                    ]
                )
            )
        ),
        # Ready once the executor has registered with BuildBuddy, not merely once the VM runs, so a rollout does
        # not restart the next member while the pool has no executor. `/readyz` answers 200 when registered and 503
        # otherwise, on the executor's HTTP port; it rejects a request that does not name the server type.
        readiness_probe=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbe(
            http_get=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGet(
                path="/readyz",
                port=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGetPort.from_number(
                    8080
                ),
                http_headers=[
                    VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecReadinessProbeHttpGetHttpHeaders(
                        name="server-type", value="buildbuddy-executor"
                    )
                ],
            ),
            period_seconds=10,
            failure_threshold=3,
            success_threshold=1,
        ),
        termination_grace_period_seconds=_VM_SHUTDOWN_GRACE_SECONDS,
        ports=[],
        disks={
            "work": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumes(
                name="work",
                data_volume=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesDataVolume(name="work"),
            ),
            "bbkey": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumes(
                name="buildbuddy-key",
                secret=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesSecret(
                    secret_name="buildbuddy-api-key"
                ),
            ),
            "bbconfig": VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumes(
                name="worker-config",
                config_map=VirtualMachinePoolSpecVirtualMachineTemplateSpecTemplateSpecVolumesConfigMap(name=NAME),
            ),
        },
        # CDI creates one claim per VM from this template: a blank disk image on a filesystem volume on the node's
        # SSD pool. Not a raw block volume: CDI's importer runs as a non-root user, which cannot open the device.
        # TODO(https://github.com/agentydragon/ducktape/issues/15297): use raw block once containerd on these nodes
        # sets device_ownership_from_security_context.
        # The contents rebuild, so a single local copy is enough. Deleting the
        # member's PVC also deletes its LINSTOR volume and frees the SSD space.
        # While CDI fills it, `ClaimMisbound` on the temporary `prime-*` PVC is expected: CDI rebinds
        # that PVC's PV to `work-*`. The same event on `work-*` itself is a real fault.
        data_volume_templates=[
            VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplates(
                metadata={"name": "work"},
                spec=VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpec(
                    source=VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecSource(blank={}),
                    storage=VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorage(
                        access_modes=["ReadWriteOnce"],
                        storage_class_name=piraeus_storage.SSD_LOCAL_DELETE,
                        volume_mode="Filesystem",
                        resources=VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorageResources(
                            requests={
                                "storage": VirtualMachinePoolSpecVirtualMachineTemplateSpecDataVolumeTemplatesSpecStorageResourcesRequests.from_string(
                                    "120Gi"
                                )
                            }
                        ),
                    ),
                ),
            )
        ],
        autoattach_graphics_device=False,
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    runfiles_root = Runfiles.CreateOrRaise().root()
    k8s.KubeConfigMap(
        chart,
        "guest-config",
        metadata=k8s.ObjectMeta(name=NAME, namespace=NAMESPACE),
        data={
            "executor.yaml": (runfiles_root / "ducktape/devinfra/buildbuddy/kvm/worker/executor.yaml").read_text(),
            "pool": "kvm-vm\n",
            "k3s.yaml": yaml_config({"disable-default-registry-endpoint": True}),
            "registries.yaml": yaml_config(
                {
                    "mirrors": {
                        registry: {"endpoint": [f"http://{zot.HTTP.fqdn}"], "rewrite": {"^(.*)$": f"{prefix}/$1"}}
                        for registry, prefix in (
                            ("docker.io", "docker-hub"),
                            ("ghcr.io", "ghcr"),
                            ("quay.io", "quay"),
                            ("registry.k8s.io", "k8s"),
                            ("gcr.io", "gcr"),
                        )
                    }
                }
            ),
        },
    )
    Role(
        chart,
        "pool-reader",
        metadata=ApiObjectMetadata(
            name=agent_access_profiles.BUILDBUDDY_POOL.name, namespace=agent_access_profiles.BUILDBUDDY_POOL.namespace
        ),
        rules=[
            RolePolicyRule(resources=[named_resource("pool.kubevirt.io", "virtualmachinepools", NAME)], verbs=["get"]),
            # Migrations have generated names. RBAC cannot filter by spec.vmiName.
            RolePolicyRule(
                resources=[custom_resource("kubevirt.io", "virtualmachineinstancemigrations")],
                verbs=["get", "list", "watch"],
            ),
            # The scaler uses a Prometheus query. Keep credentials out of inline trigger metadata.
            RolePolicyRule(resources=[named_resource("keda.sh", "scaledobjects", NAME)], verbs=["get"]),
        ],
    )
    agent_access_profiles.bind_static_role(
        chart, agent_access_profiles.BUILDBUDDY_POOL, agent_access_profiles.HAKU_IDENTITIES
    )
    # Each worker registers its own executor in pool `kvm-vm` and runs one action at a time.
    VirtualMachinePool(
        chart,
        "pool",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE, labels=_WORKER_LABELS),
        spec=VirtualMachinePoolSpec(
            selector=VirtualMachinePoolSpecSelector(match_labels=_WORKER_LABELS),
            virtual_machine_template=_pool_worker_template(image_pull_secret=image_automation.GITLAB_PULL_SECRET),
            # Set the initial count to KEDA's minimum; /scale fails if this field is absent.
            # Flux ignores subsequent HPA updates to it.
            replicas=_MIN_REPLICA_COUNT,
            # A template change replaces at most one VM at a time.
            max_unavailable=VirtualMachinePoolSpecMaxUnavailable.from_number(1),
        ),
    )
    # Launcher pods reach the VM pool through VMIs, importer pods through PVCs and DataVolumes.
    goldilocks.grant_owner_discovery(
        chart,
        NAMESPACE,
        [
            custom_resource("kubevirt.io", "virtualmachineinstances"),
            custom_resource("kubevirt.io", "virtualmachines"),
            custom_resource("pool.kubevirt.io", "virtualmachinepools"),
            custom_resource("", "persistentvolumeclaims"),
            custom_resource("cdi.kubevirt.io", "datavolumes"),
        ],
    )
    NetworkPolicy(
        chart,
        "pool-network",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        endpoint_selector=_WORKER_LABELS,
        # No peer: node-local Alloy scrapes the workers as the local host, which Cilium admits.
        ingress=isolate_ingress(),
        egress=[
            cilium.dns_egress(resolves=["*"]),
            EgressRule.to_fqdns(*_HTTPS_HOSTS),
            EgressRule.to_fqdns("time.cloudflare.com", port=123, protocol="UDP"),
            zot.HTTP.egress(),
        ],
    )
    k8s.KubeService(
        chart,
        "metrics-service",
        metadata=k8s.ObjectMeta(name=_METRICS_SERVICE, namespace=NAMESPACE, labels=_WORKER_LABELS),
        spec=k8s.ServiceSpec(
            selector=_WORKER_LABELS, ports=[port.k8s_service_port() for port in _SCRAPE_PORTS], type="ClusterIP"
        ),
    )
    ServiceMonitor(
        chart,
        "service-monitor",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=ServiceMonitorSpec(
            selector=ServiceMonitorSpecSelector(match_labels=_WORKER_LABELS),
            endpoints=[Endpoint.plain(port=port.name) for port in _SCRAPE_PORTS],
        ),
    )
    PrometheusRule(
        chart,
        "prometheus-rule",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PrometheusRuleSpec(
            groups=[
                _shadow_scaling_rules(),
                group(
                    NAME,
                    [
                        Rule.alert(
                            "BuildBuddyKvmPoolEmpty",
                            f"absent({_HEALTHY_WORKERS})",
                            for_="2m",
                            labels={"severity": "critical"},
                            summary="No KVM worker is registered",
                            description=(
                                "No BuildBuddy KVM worker has been registered and scrapable for 2 minutes, so tests targeting "
                                "pool kvm-vm fail immediately instead of queueing."
                            ),
                        ),
                        Rule.alert(
                            "BuildBuddyKvmAutoscalerMetricsMissing",
                            f"absent({_DEMAND_QUERY})",
                            for_="5m",
                            labels={"severity": "warning"},
                            summary="KVM worker autoscaler lacks pool metrics",
                            description="KEDA holds the current VM count until fresh pool metrics are available.",
                        ),
                        Rule.alert(
                            "BuildBuddyKvmWorkerNotReporting",
                            f"{_REPORTING_WORKERS} < {_DESIRED_REPLICAS}",
                            for_="15m",
                            labels={"severity": "warning"},
                            summary="KVM worker has not registered or is not scrapable",
                            description="The autoscaler blocks scale-down while workers are missing. Healthy workers can still request more capacity.",
                        ),
                    ],
                ),
            ]
        ),
    )
    return chart


def autoscaler_chart(app: App) -> Chart:
    chart = Chart(app, AUTOSCALER_NAME, disable_resource_name_hashes=True)
    keda.ScaledObject(
        chart,
        "scaled-object",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=keda.ScaledObjectSpec(
            scale_target_ref=keda.ScaledObjectSpecScaleTargetRef(
                api_version=VirtualMachinePool.GVK.api_version, kind=VirtualMachinePool.GVK.kind, name=NAME
            ),
            min_replica_count=_MIN_REPLICA_COUNT,
            max_replica_count=_MAX_REPLICA_COUNT,
            polling_interval=30,
            fallback=keda.ScaledObjectSpecFallback(
                failure_threshold=3,
                replicas=_MIN_REPLICA_COUNT,
                behavior=keda.ScaledObjectSpecFallbackBehavior.CURRENT_REPLICAS_IF_HIGHER,
            ),
            advanced=keda.ScaledObjectSpecAdvanced(
                horizontal_pod_autoscaler_config=keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfig(
                    behavior=keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfigBehavior(
                        scale_up=keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfigBehaviorScaleUp(
                            stabilization_window_seconds=0,
                            policies=[
                                keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfigBehaviorScaleUpPolicies(
                                    type="Pods", value=4, period_seconds=60
                                )
                            ],
                        ),
                        scale_down=keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfigBehaviorScaleDown(
                            stabilization_window_seconds=900,
                            policies=[
                                keda.ScaledObjectSpecAdvancedHorizontalPodAutoscalerConfigBehaviorScaleDownPolicies(
                                    type="Pods", value=1, period_seconds=300
                                )
                            ],
                        ),
                    )
                )
            ),
            triggers=[
                keda.ScaledObjectSpecTriggers(
                    type="prometheus",
                    metric_type="AverageValue",
                    metadata={
                        "serverAddress": f"{mimir.GATEWAY_URL}/prometheus",
                        "query": _DEMAND_QUERY,
                        "threshold": "1",
                        "ignoreNullValues": "false",
                    },
                )
            ],
        ),
    )
    return chart


def buildbuddy_kvm_worker(
    chart: Chart,
    directory: RenderedDirectory,
    executor: Kustomization,
    kubevirt: Kustomization,
    monitoring_crds: Kustomization,
    piraeus: Kustomization,
    external_secrets_operator: Kustomization,
) -> Kustomization:
    group, version = VirtualMachinePool.GVK.api_version.split("/", 1)
    return flux_kustomization(
        chart,
        NAME,
        directory,
        timeout="15m",
        suspend=False,
        ignore=[
            KustomizationSpecIgnore(
                paths=["/spec/replicas"],
                target=KustomizationSpecIgnoreTarget(
                    group=group, version=version, kind=VirtualMachinePool.GVK.kind, name=NAME, namespace=NAMESPACE
                ),
            )
        ],
        depends_on=flux_kustomization_depends_on_many(
            executor, kubevirt, monitoring_crds, piraeus, external_secrets_operator
        ),
    )
