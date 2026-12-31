"""The OT-Container-Kit redis-operator, and `valkey_instance` for the Valkey instances it manages."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import Cpu
from constructs import Construct
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecInstall,
    HelmReleaseSpecInstallCrds,
    HelmReleaseSpecInstallRemediation,
    HelmReleaseSpecUpgrade,
    HelmReleaseSpecUpgradeCrds,
)
from redis_operator_redisreplication_crds.in_.opstreelabs.redis.redis import (
    RedisReplicationSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTermsMatchExpressions,
    RedisReplicationSpecKubernetesConfigUpdateStrategy,
    RedisReplicationSpecKubernetesConfigUpdateStrategyRollingUpdate,
    RedisReplicationSpecTolerations,
)

from cluster.cdk8s import disruption_budget, namespaces, node_scheduling, piraeus_storage
from cluster.cdk8s.helm import ChartPin, helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.redis_operator.replication import RedisReplication
from cluster.cdk8s.service_ref import Pods

NAME = "valkey"
NAMESPACE = "valkey-system"
OUTPUT_DIR = f"{GENERATED_ROOT}/valkey"
_RELEASE = "redis-operator"
_OPERATOR_TAG = "v0.27.0"
# Lets a `volumeClaimTemplate` edit reach the operator's StatefulSet, which the operator
# otherwise keeps unchanged: it deletes the StatefulSet without its Pods and creates the new
# one, which adopts them. An existing Pod keeps its old claim until that claim and the Pod are
# deleted by hand.
_RECREATE_ANNOTATIONS = {
    "redis.opstreelabs.in/recreate-statefulset": "true",
    "redis.opstreelabs.in/recreate-statefulset-strategy": "orphan",
}


_CHART = ChartPin(repository="https://ot-container-kit.github.io/helm-charts", chart="redis-operator", version="0.27.0")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        vpa=Vpa.RECOMMEND,
        annotations={"description": "Redis operator for managing Valkey instances"},
    )
    helm_release(
        chart,
        _RELEASE,
        NAMESPACE,
        repository=https_helm_repository(chart, "ot-helm", "flux-system", url=_CHART.repository),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="30m",
        install=HelmReleaseSpecInstall(
            crds=HelmReleaseSpecInstallCrds.CREATE_REPLACE, remediation=HelmReleaseSpecInstallRemediation(retries=3)
        ),
        upgrade=HelmReleaseSpecUpgrade(crds=HelmReleaseSpecUpgradeCrds.CREATE_REPLACE),
        values={
            "redisOperator": {"imageTag": _OPERATOR_TAG, "initContainerImageTag": _OPERATOR_TAG},
            # `additionalRedisConfig` reaches our `valkey/valkey:8-alpine` pods only when the init
            # container generates `/etc/redis/redis.conf`, which this gate turns on.
            "featureGates": {"GenerateConfigInInitContainer": True},
        },
    )
    return chart


def valkey_instance(
    scope: Construct,
    *,
    name: str,
    namespace: str,
    description: str,
    memory_request: Size,
    cpu_limit: Cpu,
    memory_limit: Size,
    max_memory_percent_of_limit: int | None,
    storage_size: Size,
) -> RedisReplication:
    """A two-replica Valkey `RedisReplication` with a PodDisruptionBudget, one replica per OVH
    control plane on its local SSD (the OVH SSD pools exist only on the control planes).

    `max_memory_percent_of_limit=None` leaves `maxmemory` unset.
    """
    replication = RedisReplication(
        scope,
        name,
        metadata=ApiObjectMetadata(
            name=name, namespace=namespace, annotations={"description": description, **_RECREATE_ANNOTATIONS}
        ),
        image="valkey/valkey:9-alpine",
        cluster_size=2,
        cpu_request=Cpu.millis(50),
        cpu_limit=cpu_limit,
        memory_request=memory_request,
        memory_limit=memory_limit,
        max_memory_percent_of_limit=max_memory_percent_of_limit,
        storage_class=piraeus_storage.SSD_LOCAL,
        storage_size=storage_size,
        tolerations=[
            RedisReplicationSpecTolerations(
                key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists", effect="NoSchedule"
            )
        ],
        node_affinity_match=[
            RedisReplicationSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTermsMatchExpressions(
                key=node_scheduling.ZONE_LABEL, operator="In", values=[node_scheduling.HIL_OVH_ZONE]
            ),
            RedisReplicationSpecAffinityNodeAffinityRequiredDuringSchedulingIgnoredDuringExecutionNodeSelectorTermsMatchExpressions(
                key=node_scheduling.CONTROL_PLANE_TAINT_KEY, operator="Exists"
            ),
        ],
        preferred_node_affinity=None,
        # Gotcha: never drop this field once applied. Flux's server-side apply then sends
        # `updateStrategy: null`, which the CRD rejects, and the Kustomization stops applying.
        update_strategy=RedisReplicationSpecKubernetesConfigUpdateStrategy(
            rolling_update=RedisReplicationSpecKubernetesConfigUpdateStrategyRollingUpdate(partition=0),
            type="RollingUpdate",
        ),
    )
    # The operator labels its Pods `app: <name>`.
    disruption_budget.add_disruption_budget(
        scope, f"{name}-disruption-budget", name=name, pods=Pods(namespace=namespace, labels=(("app", name),))
    )
    return replication
